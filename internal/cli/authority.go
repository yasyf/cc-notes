package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/internal/store"
)

const (
	authorityImportProgress = 10 * time.Second
	authorityImportPoll     = 50 * time.Millisecond
)

// ErrAuthorityImporting reports a first import that outlasted the caller's
// managed.LockWaitEnv; it finishes in the background and a later command proceeds.
var ErrAuthorityImporting = errors.New("importing existing records into the managed authority in the background; retry shortly")

func ensureAuthority(ctx context.Context, s *store.Store, progress io.Writer) error {
	if s.AuthorityExists() {
		return nil
	}
	wait, err := managed.Wait(managed.Unbounded)
	if err != nil {
		return err
	}
	deadline := time.After(wait)
	started := time.Now()
	ticks := time.NewTicker(authorityImportProgress)
	defer ticks.Stop()
	logPath, err := s.AuthorityImportLog()
	if err != nil {
		return fmt.Errorf("import managed authority: %w", err)
	}
	for {
		if s.AuthorityExists() {
			return nil
		}
		log, locked, err := tryLockImportLog(logPath)
		if err != nil {
			return fmt.Errorf("import managed authority: %w", err)
		}
		if !locked {
			err := awaitAuthorityLock(ctx, s, progress, started, deadline, ticks.C, func() (bool, error) {
				file, ok, err := tryLockImportLog(logPath)
				if err != nil || !ok {
					return false, err
				}
				return true, file.Close()
			})
			if err != nil {
				return err
			}
			if s.AuthorityExists() {
				return nil
			}
			return readImportLogError(logPath, nil)
		}
		if s.AuthorityExists() {
			return log.Close()
		}
		rebuild, err := managed.TryLockRebuild(s.RecordsCommonDir())
		if err != nil {
			return errors.Join(fmt.Errorf("import managed authority: %w", err), log.Close())
		}
		if rebuild == nil {
			if err := log.Close(); err != nil {
				return fmt.Errorf("import managed authority: %w", err)
			}
			err := awaitAuthorityLock(ctx, s, progress, started, deadline, ticks.C, func() (bool, error) {
				file, err := managed.TryLockRebuild(s.RecordsCommonDir())
				if err != nil || file == nil {
					return false, err
				}
				return true, file.Close()
			})
			if err != nil {
				return err
			}
			continue
		}
		if err := rebuild.Close(); err != nil {
			return errors.Join(fmt.Errorf("import managed authority: %w", err), log.Close())
		}
		return startAuthorityImporter(ctx, s, log, logPath, progress, started, deadline, ticks.C)
	}
}

func tryLockImportLog(path string) (*os.File, bool, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // G304: The log path is a fixed child of the records common directory.
	if err != nil {
		return nil, false, err
	}
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, false, file.Close()
	}
	if err != nil {
		return nil, false, errors.Join(err, file.Close())
	}
	return file, true, nil
}

func awaitAuthorityLock(ctx context.Context, s *store.Store, progress io.Writer, started time.Time, deadline, ticks <-chan time.Time, released func() (bool, error)) error {
	poll := time.NewTicker(authorityImportPoll)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return ErrAuthorityImporting
		case <-ticks:
			if err := writeImportProgress(progress, started); err != nil {
				return err
			}
		case <-poll.C:
			if s.AuthorityExists() {
				return nil
			}
			done, err := released()
			if err != nil {
				return fmt.Errorf("import managed authority: %w", err)
			}
			if done {
				return nil
			}
		}
	}
}

func startAuthorityImporter(ctx context.Context, s *store.Store, log *os.File, logPath string, progress io.Writer, started time.Time, deadline, ticks <-chan time.Time) error {
	exe, err := os.Executable()
	if err != nil {
		return errors.Join(fmt.Errorf("locate executable: %w", err), log.Close())
	}
	if err := log.Truncate(0); err != nil {
		return errors.Join(fmt.Errorf("import managed authority: %w", err), log.Close())
	}
	if _, err := log.Seek(0, io.SeekStart); err != nil {
		return errors.Join(fmt.Errorf("import managed authority: %w", err), log.Close())
	}
	//nolint:gosec,noctx // G204: re-executes this binary; the import outlives ctx by design.
	importer := exec.Command(exe, "reindex", "--if-missing", "--repo="+s.Git.Dir)
	importer.Env = withoutEnv(os.Environ(), managed.LockWaitEnv)
	importer.Stdout, importer.Stderr = log, log
	importer.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := importer.Start(); err != nil {
		return errors.Join(fmt.Errorf("import managed authority: %w", err), log.Close())
	}
	if err := log.Close(); err != nil {
		return fmt.Errorf("import managed authority: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- importer.Wait() }()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return ErrAuthorityImporting
		case err := <-exited:
			if err != nil {
				return readImportLogError(logPath, err)
			}
			return nil
		case <-ticks:
			if err := writeImportProgress(progress, started); err != nil {
				return err
			}
		}
	}
}

func readImportLogError(logPath string, cause error) error {
	output, _ := os.ReadFile(logPath) //nolint:gosec // G304: The log path is a fixed child of the records common directory.
	text := strings.TrimSpace(string(output))
	if cause != nil {
		return fmt.Errorf("import managed authority: %w: %s", cause, text)
	}
	if text != "" {
		return fmt.Errorf("import managed authority: %s", text)
	}
	return errors.New("import managed authority: importer exited without creating authority")
}

func writeImportProgress(progress io.Writer, started time.Time) error {
	_, err := fmt.Fprintf(progress, "importing this clone's existing records into the managed authority, a one-time step: %s so far; the command runs when it finishes\n", time.Since(started).Round(time.Second))
	return err
}

func withoutEnv(env []string, key string) []string {
	prefix := key + "="
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		if !strings.HasPrefix(entry, prefix) {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}
