package toolserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ToolsDirEnv names the environment variable overriding the agent-core tools discovery directory.
const ToolsDirEnv = "AGENT_CORE_TOOLS_DIR"

// ListenOptions configures Unix domain socket binding and optional pointer file publication.
type ListenOptions struct {
	Name         string
	Version      string
	SocketPath   string
	ToolsDir     string
	WritePointer bool
}

// Listener wraps a bound Unix domain socket listener with its socket and pointer file paths.
type Listener struct {
	net.Listener
	SocketPath  string
	PointerPath string
}

// Listen binds a private Unix domain socket for the tool daemon and optionally publishes a pointer file.
func Listen(opts ListenOptions) (*Listener, error) {
	name := opts.Name
	if name == "" {
		name = "cc-notes"
	}
	toolsDir := opts.ToolsDir
	if toolsDir == "" && opts.SocketPath == "" {
		dir := os.Getenv(ToolsDirEnv)
		if dir == "" {
			return nil, fmt.Errorf("listen requires SocketPath, ToolsDir, or %s", ToolsDirEnv)
		}
		toolsDir = filepath.Clean(dir)
	}
	socketPath := opts.SocketPath
	pointerPath := ""
	if socketPath == "" {
		if err := ensurePrivateDir(toolsDir); err != nil {
			return nil, err
		}
		candidate := filepath.Join(toolsDir, name+".sock")
		if len(candidate) <= MaxSunPathBytes {
			socketPath = candidate
		} else {
			sum := sha256.Sum256([]byte(toolsDir + "\x00" + name))
			shortDir := filepath.Join(os.TempDir(), "agent-core-tools")
			if err := ensurePrivateDir(shortDir); err != nil {
				return nil, err
			}
			socketPath = filepath.Join(shortDir, fmt.Sprintf("%s-%s.sock", name, hex.EncodeToString(sum[:6])))
			pointerPath = filepath.Join(toolsDir, name+".json")
		}
	} else {
		socketPath = filepath.Clean(socketPath)
		if err := ensurePrivateDir(filepath.Dir(socketPath)); err != nil {
			return nil, err
		}
		if opts.WritePointer && toolsDir != "" {
			if err := ensurePrivateDir(toolsDir); err != nil {
				return nil, err
			}
			pointerPath = filepath.Join(toolsDir, name+".json")
		}
	}
	if len(socketPath) > MaxSunPathBytes {
		return nil, fmt.Errorf("socket path %q is %d bytes (max %d)", socketPath, len(socketPath), MaxSunPathBytes)
	}
	if err := clearStaleSocket(socketPath); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", socketPath, err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(socketPath)
		return nil, fmt.Errorf("chmod %s: %w", socketPath, err)
	}
	if pointerPath != "" {
		if err := writePointer(pointerPath, PointerFile{
			V:       protocolVersion,
			Name:    name,
			Socket:  socketPath,
			PID:     os.Getpid(),
			Version: opts.Version,
		}); err != nil {
			_ = ln.Close()
			_ = os.Remove(socketPath)
			return nil, err
		}
	}
	return &Listener{
		Listener:    ln,
		SocketPath:  socketPath,
		PointerPath: pointerPath,
	}, nil
}

// Close stops accepting connections and removes the listener's pointer file and socket path.
func (l *Listener) Close() error {
	err := l.Listener.Close()
	if l.PointerPath != "" {
		_ = os.Remove(l.PointerPath)
	}
	if l.SocketPath != "" {
		_ = os.Remove(l.SocketPath)
	}
	return err
}

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	//nolint:gosec // G302: private socket directory requires owner execute permission (0o700) for traversal.
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod %s: %w", dir, err)
	}
	return nil
}

func clearStaleSocket(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("path %s exists and is not a Unix socket (%s)", path, info.Mode().Type())
	}
	//nolint:gosec // G704: probing our own local Unix domain socket path for a live listener.
	conn, err := net.DialTimeout("unix", path, 200*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		return fmt.Errorf("socket %s is already served by a live process", path)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("probe socket %s: %w", path, err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale socket %s: %w", path, err)
	}
	return nil
}

func writePointer(path string, ptr PointerFile) error {
	data, err := json.Marshal(ptr)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := filepath.Join(filepath.Dir(path), fmt.Sprintf(".%s.%d.tmp", filepath.Base(path), os.Getpid()))
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write pointer %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename pointer %s: %w", path, err)
	}
	return nil
}
