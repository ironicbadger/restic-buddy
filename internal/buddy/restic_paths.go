package buddy

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
)

const (
	resticV1ContentType = "application/vnd.x.restic.rest.v1"
	resticV2ContentType = "application/vnd.x.restic.rest.v2"
)

type targetKind int

const (
	targetRepo targetKind = iota
	targetConfig
	targetList
	targetBlob
)

type resticTarget struct {
	kind       targetKind
	repo       []string
	objectType string
	objectName string
}

func (t resticTarget) typeName() string {
	if t.kind == targetConfig {
		return "config"
	}
	if t.objectType == "" {
		return "repo"
	}
	return t.objectType
}

func parseTarget(urlPath string) (resticTarget, error) {
	if !strings.HasPrefix(urlPath, "/") {
		return resticTarget{}, fmt.Errorf("path must be absolute")
	}
	trailingSlash := strings.HasSuffix(urlPath, "/")
	trimmed := strings.Trim(urlPath, "/")
	if trimmed == "" {
		return resticTarget{kind: targetRepo}, nil
	}

	segments := strings.Split(trimmed, "/")
	for _, segment := range segments {
		if !safeSegment(segment) {
			return resticTarget{}, fmt.Errorf("invalid path segment %q", segment)
		}
	}

	last := segments[len(segments)-1]
	if last == "config" {
		return resticTarget{kind: targetConfig, repo: segments[:len(segments)-1]}, nil
	}
	if trailingSlash && isObjectType(last) {
		return resticTarget{kind: targetList, repo: segments[:len(segments)-1], objectType: last}, nil
	}
	if len(segments) >= 2 && isObjectType(segments[len(segments)-2]) {
		return resticTarget{
			kind:       targetBlob,
			repo:       segments[:len(segments)-2],
			objectType: segments[len(segments)-2],
			objectName: last,
		}, nil
	}
	return resticTarget{kind: targetRepo, repo: segments}, nil
}

func safeSegment(segment string) bool {
	if segment == "" || segment == "." || segment == ".." {
		return false
	}
	for _, r := range segment {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-', r == '@', r == '+':
		default:
			return false
		}
	}
	return true
}

func isObjectType(value string) bool {
	switch value {
	case "data", "keys", "locks", "snapshots", "index":
		return true
	default:
		return false
	}
}

func objectPath(repoRoot, objectType, name string) string {
	if objectType == "data" && len(name) >= 2 {
		return filepath.Join(repoRoot, objectType, name[:2], name)
	}
	return filepath.Join(repoRoot, objectType, name)
}

func wantsResticV2(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), resticV2ContentType)
}
