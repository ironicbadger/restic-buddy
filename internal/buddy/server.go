package buddy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

type Identity struct {
	LoginName string `json:"login_name"`
	NodeName  string `json:"node_name,omitempty"`
}

type IdentityProvider interface {
	Identity(ctx context.Context, r *http.Request) (Identity, error)
}

type IdentityFunc func(ctx context.Context, r *http.Request) (Identity, error)

func (f IdentityFunc) Identity(ctx context.Context, r *http.Request) (Identity, error) {
	return f(ctx, r)
}

type UserPolicy struct {
	QuotaBytes int64
	Disabled   bool
}

type Options struct {
	DataDir               string
	DefaultQuotaBytes     int64
	AppendOnly            bool
	AllowUnknownUsers     bool
	AllowRepositoryDelete bool
	Users                 map[string]UserPolicy
	Identity              IdentityProvider
	Logger                *log.Logger
}

type Server struct {
	dataDir               string
	defaultQuotaBytes     int64
	appendOnly            bool
	allowUnknownUsers     bool
	allowRepositoryDelete bool
	users                 map[string]UserPolicy
	identity              IdentityProvider
	logger                *log.Logger
}

func NewServer(opts Options) (*Server, error) {
	if opts.Identity == nil {
		return nil, fmt.Errorf("identity provider is required")
	}
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, fmt.Errorf("data dir is required")
	}
	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return nil, err
	}

	users := make(map[string]UserPolicy, len(opts.Users))
	for login, policy := range opts.Users {
		users[normalizeLogin(login)] = policy
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}

	return &Server{
		dataDir:               opts.DataDir,
		defaultQuotaBytes:     opts.DefaultQuotaBytes,
		appendOnly:            opts.AppendOnly,
		allowUnknownUsers:     opts.AllowUnknownUsers,
		allowRepositoryDelete: opts.AllowRepositoryDelete,
		users:                 users,
		identity:              opts.Identity,
		logger:                logger,
	}, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/-/healthz") {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	user, err := s.currentUser(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if r.URL.Path == "/" || r.URL.Path == "/-/dashboard" {
		s.handleDashboard(w, r, user)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/-/whoami") {
		s.handleWhoami(w, r, user)
		return
	}

	target, err := parseTarget(r.URL.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	switch target.kind {
	case targetRepo:
		s.handleRepo(w, r, user, target)
	case targetConfig:
		s.handleConfig(w, r, user, target)
	case targetList:
		s.handleList(w, r, user, target)
	case targetBlob:
		s.handleBlob(w, r, user, target)
	default:
		http.Error(w, "unsupported path", http.StatusNotFound)
	}
}

type currentUser struct {
	Identity Identity   `json:"identity"`
	Login    string     `json:"login"`
	UserDir  string     `json:"user_dir"`
	Policy   UserPolicy `json:"-"`
}

func (s *Server) currentUser(r *http.Request) (currentUser, error) {
	identity, err := s.identity.Identity(r.Context(), r)
	if err != nil {
		return currentUser{}, fmt.Errorf("tailscale identity lookup failed: %w", err)
	}
	login := normalizeLogin(identity.LoginName)
	if login == "" {
		return currentUser{}, fmt.Errorf("tailscale identity did not include a login name")
	}

	policy, ok := s.users[login]
	if !ok {
		if !s.allowUnknownUsers {
			return currentUser{}, fmt.Errorf("%s is not allowed by config", login)
		}
		policy = UserPolicy{QuotaBytes: s.defaultQuotaBytes}
	}
	if policy.Disabled {
		return currentUser{}, fmt.Errorf("%s is disabled by config", login)
	}

	return currentUser{
		Identity: identity,
		Login:    login,
		UserDir:  safeUserDir(login),
		Policy:   policy,
	}, nil
}

func (s *Server) handleWhoami(w http.ResponseWriter, r *http.Request, user currentUser) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	userRoot, err := s.userRoot(user)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	used, err := s.usage(userRoot)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"identity":     user.Identity,
		"login":        user.Login,
		"user_dir":     user.UserDir,
		"quota_bytes":  user.Policy.QuotaBytes,
		"used_bytes":   used,
		"append_only":  s.appendOnly,
		"repo_delete":  s.allowRepositoryDelete && !s.appendOnly,
		"repo_baseurl": requestBaseURL(r),
	})
}

func (s *Server) handleRepo(w http.ResponseWriter, r *http.Request, user currentUser, target resticTarget) {
	repoRoot, err := s.repoRoot(user, target.repo)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Query().Get("create") == "true":
		if err := createRepository(repoRoot); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodDelete:
		if s.appendOnly || !s.allowRepositoryDelete {
			http.Error(w, "repository delete is disabled", http.StatusForbidden)
			return
		}
		if err := os.RemoveAll(repoRoot); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		methodNotAllowed(w, http.MethodPost, http.MethodDelete)
	}
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request, user currentUser, target resticTarget) {
	repoRoot, err := s.repoRoot(user, target.repo)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	path := filepath.Join(repoRoot, "config")

	switch r.Method {
	case http.MethodHead:
		serveHead(w, path)
	case http.MethodGet:
		serveFile(w, r, path)
	case http.MethodPost:
		if err := s.ensureRepositoryExists(repoRoot); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if err := s.storeObject(r.Context(), user, path, r.Body, target.typeName()); err != nil {
			writeStoreError(w, err)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		methodNotAllowed(w, http.MethodHead, http.MethodGet, http.MethodPost)
	}
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request, user currentUser, target resticTarget) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	repoRoot, err := s.repoRoot(user, target.repo)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.ensureRepositoryExists(repoRoot); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	entries, err := listObjects(repoRoot, target.objectType)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })

	w.Header().Set("Cache-Control", "no-store")
	if wantsResticV2(r) {
		w.Header().Set("Content-Type", resticV2ContentType)
		_ = json.NewEncoder(w).Encode(entries)
		return
	}

	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name
	}
	w.Header().Set("Content-Type", resticV1ContentType)
	_ = json.NewEncoder(w).Encode(names)
}

func (s *Server) handleBlob(w http.ResponseWriter, r *http.Request, user currentUser, target resticTarget) {
	repoRoot, err := s.repoRoot(user, target.repo)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	path := objectPath(repoRoot, target.objectType, target.objectName)

	switch r.Method {
	case http.MethodHead:
		serveHead(w, path)
	case http.MethodGet:
		serveFile(w, r, path)
	case http.MethodPost:
		if err := s.ensureRepositoryExists(repoRoot); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		if err := s.storeObject(r.Context(), user, path, r.Body, target.typeName()); err != nil {
			writeStoreError(w, err)
			return
		}
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		if s.appendOnly && target.objectType != "locks" {
			http.Error(w, "append-only mode only allows lock deletion", http.StatusForbidden)
			return
		}
		if err := removeObject(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		methodNotAllowed(w, http.MethodHead, http.MethodGet, http.MethodPost, http.MethodDelete)
	}
}

func (s *Server) ensureRepositoryExists(repoRoot string) error {
	st, err := os.Stat(repoRoot)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", repoRoot)
	}
	return nil
}

func (s *Server) userRoot(user currentUser) (string, error) {
	root := filepath.Join(s.dataDir, "users", user.UserDir)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	return root, nil
}

func (s *Server) repoRoot(user currentUser, repo []string) (string, error) {
	root, err := s.userRoot(user)
	if err != nil {
		return "", err
	}
	if len(repo) == 0 {
		repo = []string{"_root"}
	}

	parts := append([]string{root}, repo...)
	repoRoot := filepath.Join(parts...)
	rel, err := filepath.Rel(root, repoRoot)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid repository path")
	}
	return repoRoot, nil
}

func createRepository(repoRoot string) error {
	for _, dir := range []string{"data", "keys", "locks", "snapshots", "index"} {
		if err := os.MkdirAll(filepath.Join(repoRoot, dir), 0o700); err != nil {
			return err
		}
	}
	return nil
}

func normalizeLogin(login string) string {
	return strings.ToLower(strings.TrimSpace(login))
}

func safeUserDir(login string) string {
	h := sha256.Sum256([]byte(login))
	hash := hex.EncodeToString(h[:])[:12]

	var b strings.Builder
	for _, r := range login {
		switch {
		case r == '@':
			b.WriteString("_at_")
		case r == '.' || r == '_' || r == '-':
			b.WriteRune(r)
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune('-')
		default:
			b.WriteRune('-')
		}
	}
	slug := strings.Trim(b.String(), ".-_")
	if slug == "" {
		slug = "user"
	}
	return slug + "-" + hash
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func methodNotAllowed(w http.ResponseWriter, allowed ...string) {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}
