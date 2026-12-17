// Package toolserver serves the cc-notes tool catalog over a local Unix domain
// socket using Agent Core Protocol v1.
package toolserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yasyf/cc-notes/internal/mcpserver"
	"github.com/yasyf/cc-notes/internal/store"
)

const (
	defaultWriteTimeout         = 5 * time.Second
	defaultUpgradeCheckInterval = 5 * time.Second
)

// Options configures a tool protocol Server instance.
type Options struct {
	Name                 string
	Version              string
	Namespace            ToolNamespace
	DefaultExposure      string
	Catalog              *mcpserver.Catalog
	MaxFrameBytes        int
	DefaultTimeoutMS     int
	WriteTimeout         time.Duration
	UpgradeCheckInterval time.Duration
	Successor            func() string
}

// Server speaks Agent Core Protocol v1 over Unix domain socket connections.
type Server struct {
	name                 string
	version              string
	namespace            ToolNamespace
	defaultExposure      string
	maxFrameBytes        int
	defaultTimeoutMS     int
	writeTimeout         time.Duration
	upgradeCheckInterval time.Duration
	startedAt            time.Time
	successor            func() string

	catalogMu sync.RWMutex
	catalog   *mcpserver.Catalog

	connsMu  sync.Mutex
	conns    map[*clientConn]struct{}
	listener net.Listener
	draining bool
}

type clientConn struct {
	netConn net.Conn
	writeMu sync.Mutex

	inflightMu sync.Mutex
	inflight   map[string]context.CancelCauseFunc
	draining   bool
	closed     bool
}

type cancelError struct {
	reason string
}

func (e cancelError) Error() string {
	if e.reason != "" {
		return "tool call cancelled: " + e.reason
	}
	return "tool call cancelled"
}

// New constructs a Server configured with opts and default protocol limits.
func New(opts Options) *Server {
	name := opts.Name
	if name == "" {
		name = "cc-notes"
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}
	ns := opts.Namespace
	if ns.Name == "" {
		ns.Name = name
	}
	if ns.Instructions == "" && opts.Catalog != nil {
		ns.Instructions = opts.Catalog.Instructions()
	}
	exposure := opts.DefaultExposure
	if exposure == "" {
		exposure = "deferred"
	}
	maxFrame := opts.MaxFrameBytes
	if maxFrame < 1024 {
		maxFrame = defaultMaxFrameBytes
	}
	timeoutMS := opts.DefaultTimeoutMS
	if timeoutMS < 1 {
		timeoutMS = DefaultTimeoutMS
	}
	writeTimeout := opts.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = defaultWriteTimeout
	}
	upgradeInterval := opts.UpgradeCheckInterval
	if upgradeInterval <= 0 {
		upgradeInterval = defaultUpgradeCheckInterval
	}
	return &Server{
		name:                 name,
		version:              version,
		namespace:            ns,
		defaultExposure:      exposure,
		maxFrameBytes:        maxFrame,
		defaultTimeoutMS:     timeoutMS,
		writeTimeout:         writeTimeout,
		upgradeCheckInterval: upgradeInterval,
		startedAt:            time.Now(),
		successor:            opts.Successor,
		catalog:              opts.Catalog,
		conns:                map[*clientConn]struct{}{},
	}
}

func (s *Server) currentCatalog() *mcpserver.Catalog {
	s.catalogMu.RLock()
	defer s.catalogMu.RUnlock()
	return s.catalog
}

// SetCatalog replaces the active tool catalog and notifies connected clients with reason.
func (s *Server) SetCatalog(catalog *mcpserver.Catalog, reason string) {
	s.catalogMu.Lock()
	s.catalog = catalog
	s.catalogMu.Unlock()
	s.NotifyToolsChanged(reason)
}

func (s *Server) writePeer(cc *clientConn, v any, maxBytes int) error {
	err := writeFrame(cc.netConn, &cc.writeMu, v, maxBytes, s.writeTimeout)
	if err != nil && !errors.Is(err, errFrameTooLarge) {
		s.removeConn(cc)
		_ = cc.netConn.Close()
	}
	return err
}

// NotifyToolsChanged broadcasts a tools.changed notification with reason to all connected peers.
func (s *Server) NotifyToolsChanged(reason string) {
	msg := toolsChanged{
		V:      protocolVersion,
		Type:   "tools.changed",
		Reason: reason,
	}
	s.connsMu.Lock()
	targets := make([]*clientConn, 0, len(s.conns))
	for cc := range s.conns {
		targets = append(targets, cc)
	}
	s.connsMu.Unlock()
	var wg sync.WaitGroup
	for _, cc := range targets {
		wg.Add(1)
		go func(peer *clientConn) {
			defer wg.Done()
			_ = s.writePeer(peer, msg, defaultControlFrameBytes)
		}(cc)
	}
	wg.Wait()
}

func (s *Server) isDraining() bool {
	s.connsMu.Lock()
	draining := s.draining
	s.connsMu.Unlock()
	return draining
}

func (s *Server) beginDrain(exclude *clientConn) {
	s.connsMu.Lock()
	if s.draining {
		s.connsMu.Unlock()
		return
	}
	s.draining = true
	ln := s.listener
	targets := make([]*clientConn, 0, len(s.conns))
	for cc := range s.conns {
		targets = append(targets, cc)
	}
	s.connsMu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	for _, cc := range targets {
		cc.markDraining(cc != exclude)
	}
}

func (s *Server) checkUpgrade(exclude *clientConn) bool {
	if s.isDraining() {
		return true
	}
	if s.successor == nil || s.successor() == "" {
		return false
	}
	s.beginDrain(exclude)
	return true
}

// Serve accepts and handles client connections on ln until ctx is cancelled or the server drains for an upgrade.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	s.connsMu.Lock()
	s.listener = ln
	alreadyDraining := s.draining
	s.connsMu.Unlock()
	if alreadyDraining {
		_ = ln.Close()
		return nil
	}
	defer func() {
		s.connsMu.Lock()
		if s.listener == ln {
			s.listener = nil
		}
		s.connsMu.Unlock()
	}()

	var wg sync.WaitGroup
	stopClose := context.AfterFunc(ctx, func() {
		_ = ln.Close()
		s.closeAllConns()
	})
	defer stopClose()

	watchCtx, cancelWatch := context.WithCancel(ctx)
	var watchWG sync.WaitGroup
	if s.successor != nil {
		watchWG.Add(1)
		go func() {
			defer watchWG.Done()
			ticker := time.NewTicker(s.upgradeCheckInterval)
			defer ticker.Stop()
			for {
				select {
				case <-watchCtx.Done():
					return
				case <-ticker.C:
					if s.checkUpgrade(nil) {
						return
					}
				}
			}
		}()
	}
	defer func() {
		cancelWatch()
		watchWG.Wait()
	}()

	for {
		netConn, err := ln.Accept()
		if err != nil {
			wg.Wait()
			if ctx.Err() != nil || s.isDraining() || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		cc := &clientConn{
			netConn:  netConn,
			inflight: map[string]context.CancelCauseFunc{},
		}
		if !s.addConn(cc) {
			_ = netConn.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.serveConn(ctx, cc)
		}()
	}
}

func (s *Server) addConn(cc *clientConn) bool {
	s.connsMu.Lock()
	defer s.connsMu.Unlock()
	if s.draining {
		return false
	}
	s.conns[cc] = struct{}{}
	return true
}

func (s *Server) removeConn(cc *clientConn) {
	s.connsMu.Lock()
	delete(s.conns, cc)
	s.connsMu.Unlock()
}

func (s *Server) closeAllConns() {
	s.connsMu.Lock()
	targets := make([]*clientConn, 0, len(s.conns))
	for cc := range s.conns {
		targets = append(targets, cc)
	}
	s.connsMu.Unlock()
	for _, cc := range targets {
		_ = cc.netConn.Close()
	}
}

func (cc *clientConn) markDraining(closeIfIdle bool) {
	cc.inflightMu.Lock()
	cc.draining = true
	idle := len(cc.inflight) == 0
	cc.inflightMu.Unlock()
	if closeIfIdle && idle {
		_ = cc.netConn.Close()
	}
}

func (cc *clientConn) closeIfDrained() {
	cc.inflightMu.Lock()
	shouldClose := cc.draining && len(cc.inflight) == 0
	cc.inflightMu.Unlock()
	if shouldClose {
		_ = cc.netConn.Close()
	}
}

func (cc *clientConn) cancelAll() {
	cc.inflightMu.Lock()
	cc.closed = true
	cancels := make([]context.CancelCauseFunc, 0, len(cc.inflight))
	for id, cancel := range cc.inflight {
		cancels = append(cancels, cancel)
		delete(cc.inflight, id)
	}
	cc.inflightMu.Unlock()
	for _, cancel := range cancels {
		cancel(errors.New("connection closed"))
	}
}

func (cc *clientConn) registerInflight(id string, cancel context.CancelCauseFunc) (admitted, draining bool) {
	cc.inflightMu.Lock()
	defer cc.inflightMu.Unlock()
	if cc.closed || cc.draining {
		return false, cc.draining
	}
	if _, exists := cc.inflight[id]; exists {
		return false, false
	}
	cc.inflight[id] = cancel
	return true, false
}

func (cc *clientConn) finishInflight(id string) {
	cc.inflightMu.Lock()
	delete(cc.inflight, id)
	shouldClose := cc.draining && len(cc.inflight) == 0
	cc.inflightMu.Unlock()
	if shouldClose {
		_ = cc.netConn.Close()
	}
}

func (cc *clientConn) cancelInflight(id, reason string) {
	cc.inflightMu.Lock()
	cancel := cc.inflight[id]
	cc.inflightMu.Unlock()
	if cancel != nil {
		cancel(cancelError{reason: reason})
	}
}

func (s *Server) serveConn(parentCtx context.Context, cc *clientConn) {
	connCtx, cancelConn := context.WithCancel(parentCtx)
	var callWG sync.WaitGroup
	defer func() {
		cancelConn()
		cc.cancelAll()
		s.removeConn(cc)
		_ = cc.netConn.Close()
		callWG.Wait()
	}()

	reader := bufio.NewReaderSize(cc.netConn, 64*1024)
	for {
		line, err := readLine(reader, s.maxFrameBytes)
		if err != nil {
			if errors.Is(err, errFrameTooLarge) {
				_ = s.sendError(cc, "", "frame_too_large", fmt.Sprintf("frame exceeds %d byte limit", s.maxFrameBytes))
			}
			return
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var env envelope
		if err := json.Unmarshal(line, &env); err != nil {
			_ = s.sendError(cc, "", "invalid_json", err.Error())
			continue
		}
		if env.Type == "hello" {
			if len(line) > defaultControlFrameBytes {
				_ = s.sendError(cc, env.ID, "frame_too_large", "hello frame exceeds 64 KiB limit")
				return
			}
			if closeAfter := s.handleHello(cc, line, env); closeAfter {
				return
			}
			continue
		}
		if env.V == nil || *env.V != protocolVersion {
			_ = s.sendError(cc, env.ID, "unsupported_version", "only protocol v1 is supported")
			continue
		}
		switch env.Type {
		case "health.ping":
			if len(line) > defaultControlFrameBytes {
				_ = s.sendError(cc, env.ID, "frame_too_large", "health.ping frame exceeds 64 KiB limit")
				return
			}
			s.handleHealthPing(cc, line)
		case "tools.list":
			if len(line) > defaultControlFrameBytes {
				_ = s.sendError(cc, env.ID, "frame_too_large", "tools.list frame exceeds 64 KiB limit")
				return
			}
			s.handleToolsList(cc, line)
		case "tools.call":
			s.handleToolsCall(connCtx, cc, line, &callWG)
		case "tools.cancel":
			if len(line) > defaultControlFrameBytes {
				_ = s.sendError(cc, "", "frame_too_large", "tools.cancel frame exceeds 64 KiB limit")
				return
			}
			s.handleToolsCancel(cc, line)
		default:
			_ = s.sendError(cc, env.ID, "unknown_type", fmt.Sprintf("unknown message type %q", env.Type))
		}
	}
}

func (s *Server) sendError(cc *clientConn, id, code, message string) error {
	return s.writePeer(cc, protocolError{
		V:       protocolVersion,
		Type:    "error",
		ID:      id,
		Code:    code,
		Message: message,
	}, defaultControlFrameBytes)
}

func (s *Server) handleHello(cc *clientConn, line []byte, env envelope) bool {
	var req helloRequest
	if err := decodeStrict(line, &req); err != nil {
		_ = s.sendError(cc, env.ID, "invalid_request", err.Error())
		return false
	}
	if req.ID == "" || req.MinV < 1 || req.MaxV < req.MinV || req.Client.Name == "" || req.Client.Version == "" || req.Client.PID < 1 {
		_ = s.sendError(cc, req.ID, "invalid_request", "hello requires id, valid min_v/max_v, and client name/version/pid")
		return false
	}
	if req.Client.Harness != "" && !isValidHarness(req.Client.Harness) {
		_ = s.sendError(cc, req.ID, "invalid_request", fmt.Sprintf("invalid harness %q", req.Client.Harness))
		return false
	}
	if protocolVersion < req.MinV || protocolVersion > req.MaxV || req.V != protocolVersion {
		_ = s.sendError(cc, req.ID, "unsupported_version", fmt.Sprintf("server supports protocol v%d; client requested [%d, %d]", protocolVersion, req.MinV, req.MaxV))
		return true
	}
	catalog := s.currentCatalog()
	instr := s.namespace.Instructions
	if instr == "" && catalog != nil {
		instr = catalog.Instructions()
	}
	_ = s.writePeer(cc, helloOK{
		V:         protocolVersion,
		Type:      "hello.ok",
		ID:        req.ID,
		SelectedV: protocolVersion,
		Server: helloServer{
			Name:         s.name,
			Version:      s.version,
			PID:          os.Getpid(),
			Role:         "tool_daemon",
			Instructions: instr,
		},
		Capabilities: []string{"streaming", "cancel", "structured_content", "tools_changed"},
		Limits: &helloLimits{
			MaxFrameBytes:    s.maxFrameBytes,
			DefaultTimeoutMS: s.defaultTimeoutMS,
		},
	}, defaultControlFrameBytes)
	return false
}

func (s *Server) handleHealthPing(cc *clientConn, line []byte) {
	var req healthPing
	if err := decodeStrict(line, &req); err != nil {
		_ = s.sendError(cc, req.ID, "invalid_request", err.Error())
		return
	}
	if req.ID == "" {
		_ = s.sendError(cc, "", "invalid_request", "health.ping requires id")
		return
	}
	_ = s.writePeer(cc, healthOK{
		V:        protocolVersion,
		Type:     "health.ok",
		ID:       req.ID,
		OK:       true,
		PID:      os.Getpid(),
		UptimeMS: time.Since(s.startedAt).Milliseconds(),
	}, defaultControlFrameBytes)
}

func (s *Server) sendClosing(cc *clientConn, id string) {
	retryable := true
	_ = s.writePeer(cc, protocolError{
		V:         protocolVersion,
		Type:      "error",
		ID:        id,
		Code:      "session_closing",
		Message:   "daemon restarting for binary upgrade",
		Retryable: &retryable,
	}, defaultControlFrameBytes)
	cc.closeIfDrained()
}

func (s *Server) handleToolsList(cc *clientConn, line []byte) {
	var req toolsListRequest
	if err := decodeStrict(line, &req); err != nil {
		_ = s.sendError(cc, req.ID, "invalid_request", err.Error())
		return
	}
	if req.ID == "" {
		_ = s.sendError(cc, "", "invalid_request", "tools.list requires id")
		return
	}
	if s.checkUpgrade(cc) {
		s.sendClosing(cc, req.ID)
		return
	}
	catalog := s.currentCatalog()
	catTools := catalog.Tools()
	descriptors := make([]ToolDescriptor, len(catTools))
	for i, ct := range catTools {
		ann := ct.Annotations
		descriptors[i] = ToolDescriptor{
			Name:          ct.Name,
			Description:   ct.Description,
			InputSchema:   ct.InputSchema,
			Annotations:   &ann,
			Exposure:      s.defaultExposure,
			ExecutionMode: ct.ExecutionMode,
		}
	}
	ns := s.namespace
	if ns.Instructions == "" {
		ns.Instructions = catalog.Instructions()
	}
	_ = s.writePeer(cc, ToolsListOK{
		V:         protocolVersion,
		Type:      "tools.list.ok",
		ID:        req.ID,
		Namespace: ns,
		Tools:     descriptors,
	}, s.maxFrameBytes)
}

func (s *Server) handleToolsCancel(cc *clientConn, line []byte) {
	var req toolsCancel
	if err := decodeStrict(line, &req); err != nil {
		_ = s.sendError(cc, "", "invalid_request", err.Error())
		return
	}
	if req.TargetID == "" {
		_ = s.sendError(cc, "", "invalid_request", "tools.cancel requires target_id")
		return
	}
	cc.cancelInflight(req.TargetID, req.Reason)
}

func (s *Server) handleToolsCall(connCtx context.Context, cc *clientConn, line []byte, callWG *sync.WaitGroup) {
	var req toolsCallRequest
	if err := decodeStrict(line, &req); err != nil {
		_ = s.sendError(cc, req.ID, "invalid_request", err.Error())
		return
	}
	if req.ID == "" || req.Name == "" {
		_ = s.sendError(cc, req.ID, "invalid_request", "tools.call requires id and name")
		return
	}
	if s.checkUpgrade(cc) {
		s.sendClosing(cc, req.ID)
		return
	}
	trimmedArgs := bytes.TrimSpace(req.Arguments)
	if len(trimmedArgs) == 0 || trimmedArgs[0] != '{' {
		_ = s.sendError(cc, req.ID, "invalid_request", "tools.call requires arguments object")
		return
	}
	if !isValidHarness(req.Context.Harness) || req.Context.SessionID == "" || req.Context.CWD == "" {
		_ = s.sendError(cc, req.ID, "invalid_request", "tools.call context requires valid harness, session_id, and cwd")
		return
	}
	catalog := s.currentCatalog()
	if !catalog.Has(req.Name) {
		_ = s.sendError(cc, req.ID, "unknown_tool", fmt.Sprintf("unknown tool %q", req.Name))
		return
	}

	if req.Context.DeadlineUnixMS < 0 {
		_ = s.sendError(cc, req.ID, "invalid_request", "deadline_unix_ms must be non-negative")
		return
	}
	deadline := time.Now().Add(time.Duration(s.defaultTimeoutMS) * time.Millisecond)
	if req.Context.DeadlineUnixMS > 0 {
		deadline = time.UnixMilli(req.Context.DeadlineUnixMS)
	}
	callCtx, cancelCause := context.WithCancelCause(connCtx)
	callCtx, deadlineCancel := context.WithDeadline(callCtx, deadline)
	admitted, draining := cc.registerInflight(req.ID, cancelCause)
	if !admitted {
		deadlineCancel()
		cancelCause(nil)
		if draining {
			s.sendClosing(cc, req.ID)
			return
		}
		_ = s.sendError(cc, req.ID, "invalid_request", fmt.Sprintf("duplicate in-flight request id %q", req.ID))
		return
	}

	streamProgress := req.Context.StreamProgress == nil || *req.Context.StreamProgress

	callWG.Add(1)
	go func() {
		defer callWG.Done()
		defer cc.finishInflight(req.ID)
		defer func() {
			deadlineCancel()
			cancelCause(nil)
		}()

		runCtx := store.WithWorkdir(callCtx, req.Context.CWD)
		runCtx = store.WithSession(runCtx, req.Context.SessionID)
		if len(req.Context.Env) > 0 {
			runCtx = store.WithCallEnv(runCtx, req.Context.Env)
		}
		if streamProgress {
			var seq atomic.Int64
			runCtx = mcpserver.WithProgress(runCtx, func(p mcpserver.Progress) {
				if connCtx.Err() != nil {
					return
				}
				n := int(seq.Add(1))
				_ = s.writePeer(cc, toolsProgress{
					V:        protocolVersion,
					Type:     "tools.progress",
					ID:       req.ID,
					Seq:      n,
					Message:  p.Message,
					Progress: p.Progress,
					Total:    p.Total,
					Content:  p.Content,
					Details:  p.Details,
				}, defaultProgressFrameBytes)
			})
		}

		start := time.Now()
		var outcome *mcpserver.CallOutcome
		if err := callCtx.Err(); err != nil {
			outcome = mapContextError(callCtx, err)
		} else {
			outcome, _ = catalog.Call(runCtx, req.Name, trimmedArgs)
			if err := callCtx.Err(); err != nil {
				outcome = mapContextError(callCtx, err)
			}
		}
		elapsedMS := float64(time.Since(start).Microseconds()) / 1000.0

		if connCtx.Err() != nil {
			return
		}

		result := toolsResult{
			V:         protocolVersion,
			Type:      "tools.result",
			ID:        req.ID,
			IsError:   outcome.IsError,
			Content:   outcome.Content,
			ElapsedMS: elapsedMS,
		}
		if result.Content == nil {
			result.Content = []mcpserver.ContentBlock{}
		}
		if outcome.StructuredContent != nil {
			result.StructuredContent = outcome.StructuredContent
		}
		if outcome.IsError {
			result.Error = outcome.Error
		}
		if err := s.writePeer(cc, result, s.maxFrameBytes); errors.Is(err, errFrameTooLarge) {
			_ = s.sendError(cc, req.ID, "frame_too_large", fmt.Sprintf("tools.result exceeds %d byte limit", s.maxFrameBytes))
		}
	}()
}

func mapContextError(ctx context.Context, err error) *mcpserver.CallOutcome {
	if errors.Is(err, context.DeadlineExceeded) {
		retryable := true
		msg := "tool call timed out"
		return &mcpserver.CallOutcome{
			IsError: true,
			Content: []mcpserver.ContentBlock{{Type: "text", Text: msg}},
			Error: &mcpserver.ToolError{
				Code:      "timeout",
				Message:   msg,
				Retryable: &retryable,
			},
		}
	}
	retryable := false
	msg := "tool call cancelled"
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		msg = cause.Error()
	}
	return &mcpserver.CallOutcome{
		IsError: true,
		Content: []mcpserver.ContentBlock{{Type: "text", Text: msg}},
		Error: &mcpserver.ToolError{
			Code:      "cancelled",
			Message:   msg,
			Retryable: &retryable,
		},
	}
}

// ServeUDS starts a retained-pool tool server listening on the Unix socket configured by listenOpts.
func ServeUDS(ctx context.Context, cfg mcpserver.Config, listenOpts ListenOptions) error {
	pool := NewRetainedPool(defaultPoolCapacity)
	defer pool.Close()

	cfg.RetainedFor = pool.Get
	successor := cfg.Successor
	cfg.Successor = nil
	if successor == nil {
		if self, err := os.Executable(); err == nil {
			if succ, err := mcpserver.Successor(self, os.Args[0]); err == nil {
				successor = succ
			}
		}
	}

	catalog := mcpserver.NewCatalog(cfg)
	if listenOpts.Name == "" {
		listenOpts.Name = "cc-notes"
	}
	if listenOpts.Version == "" {
		listenOpts.Version = cfg.Version
	}

	ln, err := Listen(listenOpts)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()

	srv := New(Options{
		Name:    listenOpts.Name,
		Version: cfg.Version,
		Namespace: ToolNamespace{
			Name:        "cc-notes",
			Aliases:     []string{"cc_notes", "ccn"},
			Description: "Git-native notes, tasks, answers, docs, logs, plans, investigations, runbooks, and papercuts per repository.",
		},
		DefaultExposure: "deferred",
		Catalog:         catalog,
		Successor:       successor,
	})
	return srv.Serve(ctx, ln)
}
