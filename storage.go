package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Store resolves object keys against VOD and live roots.
type Store struct {
	vodRoot     string
	vodRootAbs  string
	liveRoot    string
	liveRootAbs string
}

func newStore(vodRoot, liveRoot string) *Store {
	s := &Store{
		vodRoot:  strings.TrimRight(vodRoot, "/"),
		liveRoot: strings.TrimRight(liveRoot, "/"),
	}
	if s.vodRoot != "" {
		s.vodRootAbs, _ = filepath.Abs(s.vodRoot)
	}
	if s.liveRoot != "" {
		s.liveRootAbs, _ = filepath.Abs(s.liveRoot)
	}
	return s
}

func (s *Store) resolve(objectPath string) (string, error) {
	objectPath = strings.TrimLeft(objectPath, "/")
	if objectPath == "" || strings.Contains(objectPath, "..") {
		return "", fmt.Errorf("invalid path")
	}

	if strings.HasPrefix(objectPath, "live_media/") || strings.HasPrefix(objectPath, "live/") {
		if s.liveRoot == "" {
			return "", fmt.Errorf("live root not configured")
		}
		rel := objectPath
		if strings.HasPrefix(rel, "live_media/") {
			rel = strings.TrimPrefix(rel, "live_media/")
		} else {
			rel = strings.TrimPrefix(rel, "live/")
		}
		full := filepath.Join(s.liveRoot, filepath.FromSlash(rel))
		if !underRoot(s.liveRootAbs, full) {
			return "", fmt.Errorf("path escape")
		}
		return full, nil
	}

	if s.vodRoot == "" {
		return "", fmt.Errorf("vod root not configured")
	}
	full := filepath.Join(s.vodRoot, filepath.FromSlash(objectPath))
	if !underRoot(s.vodRootAbs, full) {
		return "", fmt.Errorf("path escape")
	}
	return full, nil
}

func underRoot(rootAbs, full string) bool {
	if rootAbs == "" {
		return false
	}
	fullAbs, err := filepath.Abs(full)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, fullAbs)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

type ObjectInfo struct {
	Path    string
	Size    int64
	ModTime time.Time
}

func (s *Store) Stat(objectPath string) (*ObjectInfo, error) {
	full, err := s.resolve(objectPath)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(full)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("is a directory")
	}
	return &ObjectInfo{Path: full, Size: st.Size(), ModTime: st.ModTime()}, nil
}

func (s *Store) Open(objectPath string) (*os.File, *ObjectInfo, error) {
	info, err := s.Stat(objectPath)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(info.Path)
	if err != nil {
		return nil, nil, err
	}
	return f, info, nil
}

func (s *Store) ReadAll(objectPath string) ([]byte, error) {
	f, _, err := s.Open(objectPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func (s *Store) ListM3U8(dirObjectPath string) ([]string, error) {
	dirObjectPath = strings.Trim(dirObjectPath, "/")
	full, err := s.resolveDir(dirObjectPath)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(full)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.EqualFold(filepath.Ext(name), ".m3u8") {
			if dirObjectPath == "" {
				out = append(out, name)
			} else {
				out = append(out, dirObjectPath+"/"+name)
			}
		}
	}
	return out, nil
}

func (s *Store) resolveDir(objectPath string) (string, error) {
	objectPath = strings.TrimLeft(objectPath, "/")
	if strings.Contains(objectPath, "..") {
		return "", fmt.Errorf("invalid path")
	}

	if objectPath == "" {
		if s.vodRoot == "" {
			return "", fmt.Errorf("vod root not configured")
		}
		return s.vodRoot, nil
	}

	if strings.HasPrefix(objectPath, "live_media/") || strings.HasPrefix(objectPath, "live/") {
		if s.liveRoot == "" {
			return "", fmt.Errorf("live root not configured")
		}
		rel := objectPath
		if strings.HasPrefix(rel, "live_media/") {
			rel = strings.TrimPrefix(rel, "live_media/")
		} else {
			rel = strings.TrimPrefix(rel, "live/")
		}
		full := filepath.Join(s.liveRoot, filepath.FromSlash(rel))
		if !underRoot(s.liveRootAbs, full) {
			return "", fmt.Errorf("path escape")
		}
		return full, nil
	}

	if s.vodRoot == "" {
		return "", fmt.Errorf("vod root not configured")
	}
	full := filepath.Join(s.vodRoot, filepath.FromSlash(objectPath))
	if !underRoot(s.vodRootAbs, full) {
		return "", fmt.Errorf("path escape")
	}
	return full, nil
}
