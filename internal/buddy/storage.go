package buddy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type listEntry struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type storeError struct {
	status int
	msg    string
	err    error
}

func (e storeError) Error() string {
	if e.err != nil {
		return e.msg + ": " + e.err.Error()
	}
	return e.msg
}

func (e storeError) Unwrap() error {
	return e.err
}

func (s *Server) storeObject(ctx context.Context, user currentUser, dest string, body io.Reader, typeName string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	userRoot, err := s.userRoot(user)
	if err != nil {
		return err
	}
	used, err := s.usage(userRoot)
	if err != nil {
		return err
	}

	oldSize := int64(0)
	if st, err := os.Stat(dest); err == nil {
		if s.appendOnly {
			return storeError{status: http.StatusForbidden, msg: "append-only mode does not allow overwrites"}
		}
		oldSize = st.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	available := int64(-1)
	if user.Policy.QuotaBytes >= 0 {
		available = user.Policy.QuotaBytes - (used - oldSize)
		if available < 0 {
			return storeError{status: http.StatusRequestEntityTooLarge, msg: "quota exceeded"}
		}
	}

	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".upload-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	var copied int64
	if available >= 0 {
		copied, err = io.Copy(tmp, io.LimitReader(body, available+1))
		if err == nil && copied > available {
			err = storeError{status: http.StatusRequestEntityTooLarge, msg: "quota exceeded"}
		}
	} else {
		copied, err = io.Copy(tmp, body)
	}
	if err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if copied == 0 && typeName != "config" {
		return storeError{status: http.StatusBadRequest, msg: "empty restic object"}
	}

	if s.appendOnly {
		if _, err := os.Stat(dest); err == nil {
			return storeError{status: http.StatusForbidden, msg: "append-only mode does not allow overwrites"}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	if !s.appendOnly {
		if err := os.Remove(dest); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return err
	}
	return nil
}

func (s *Server) usage(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".tmp" || strings.HasPrefix(name, ".upload-") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".upload-") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	return total, err
}

func listObjects(repoRoot, objectType string) ([]listEntry, error) {
	root := filepath.Join(repoRoot, objectType)
	entries := []listEntry{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entries = append(entries, listEntry{Name: filepath.Base(path), Size: info.Size()})
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return entries, nil
	}
	return entries, err
}

func serveHead(w http.ResponseWriter, path string) {
	st, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Length", fmt.Sprintf("%d", st.Size()))
	w.WriteHeader(http.StatusOK)
}

func serveFile(w http.ResponseWriter, r *http.Request, path string) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filepath.Base(path), st.ModTime(), f)
}

func removeObject(path string) error {
	return os.Remove(path)
}

func writeStoreError(w http.ResponseWriter, err error) {
	var se storeError
	if errors.As(err, &se) {
		http.Error(w, se.Error(), se.status)
		return
	}
	if errors.Is(err, context.Canceled) {
		http.Error(w, "request canceled", http.StatusRequestTimeout)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}
