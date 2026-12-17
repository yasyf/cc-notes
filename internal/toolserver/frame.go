package toolserver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

var errFrameTooLarge = errors.New("frame exceeds maximum byte limit")

func readLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var line []byte
	overflow := false
	for {
		chunk, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if !overflow {
				if len(line)+len(chunk) > maxBytes {
					overflow = true
					line = nil
				} else {
					line = append(line, chunk...)
				}
			}
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if overflow {
					return nil, errFrameTooLarge
				}
				if len(line) == 0 && len(chunk) == 0 {
					return nil, io.EOF
				}
				if len(line)+len(chunk) > maxBytes {
					return nil, errFrameTooLarge
				}
				line = append(line, chunk...)
				return trimOptionalCR(line), nil
			}
			return nil, err
		}
		if overflow {
			return nil, errFrameTooLarge
		}
		body := chunk[:len(chunk)-1]
		if len(line)+len(body) > maxBytes {
			return nil, errFrameTooLarge
		}
		line = append(line, body...)
		return trimOptionalCR(line), nil
	}
}

func trimOptionalCR(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\r' {
		return b[:len(b)-1]
	}
	return b
}

func decodeStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing tokens")
	}
	return nil
}

func writeFrame(conn net.Conn, mu *sync.Mutex, v any, maxBytes int, timeout time.Duration) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(data) > maxBytes {
		return fmt.Errorf("%w: %d > %d", errFrameTooLarge, len(data), maxBytes)
	}
	data = append(data, '\n')
	mu.Lock()
	defer mu.Unlock()
	if timeout > 0 {
		if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
			return err
		}
		defer func() { _ = conn.SetWriteDeadline(time.Time{}) }()
	}
	_, err = conn.Write(data)
	return err
}
