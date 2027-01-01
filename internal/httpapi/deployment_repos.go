package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/huangchengsir/pipewright/internal/tenantdb"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/huangchengsir/pipewright/internal/audit"
	"github.com/huangchengsir/pipewright/internal/gitauth"
	"github.com/huangchengsir/pipewright/internal/project"
	"github.com/huangchengsir/pipewright/internal/vault"
)

// 「部署仓库」:供 Stack服务选择部署文件来源(模板 compose.yaml 与部署脚本路径)。
// 与 projects 表完全分离,只保存 git 凭据引用,明文始终走凭据保险库。
type deploymentRepoRecord struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	RepoURL         string `json:"repoUrl"`
	DefaultBranch   string `json:"defaultBranch"`
	CredentialID    string `json:"credentialId"`
	CredentialName  string `json:"credentialName"`
	AppUser         string `json:"appUser"`
	InsecureSkipTLS bool   `json:"insecureSkipTls"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
}

type deploymentRepoInput struct {
	Name            string `json:"name"`
	RepoURL         string `json:"repoUrl"`
	DefaultBranch   string `json:"defaultBranch"`
	CredentialID    string `json:"credentialId"`
	AppUser         string `json:"appUser"`
	InsecureSkipTLS bool   `json:"insecureSkipTls"`
	// Aliases accepted for API ergonomics; normalized into InsecureSkipTLS.
	SkipTLSVerify bool `json:"skipTlsVerify,omitempty"`
	SkipTLS       bool `json:"skipTls,omitempty"`
}

type deploymentRepoUpdateInput struct {
	Name            *string `json:"name"`
	RepoURL         *string `json:"repoUrl"`
	DefaultBranch   *string `json:"defaultBranch"`
	CredentialID    *string `json:"credentialId"`
	AppUser         *string `json:"appUser"`
	InsecureSkipTLS *bool   `json:"insecureSkipTls"`
	SkipTLSVerify   *bool   `json:"skipTlsVerify"`
	SkipTLS         *bool   `json:"skipTls"`
}

type deploymentRepoStore struct {
	db *sql.DB
}

func newDeploymentRepoStore(db *sql.DB) *deploymentRepoStore {
	if db == nil {
		return nil
	}
	return &deploymentRepoStore{db: db}
}

const deploymentRepoColumns = `d.id, d.name, d.repo_url, d.default_branch, d.credential_id, COALESCE(c.name, ''), d.app_user, d.insecure_skip_tls, d.created_at, d.updated_at`

func scanDeploymentRepo(sc scanner) (deploymentRepoRecord, error) {
	var rec deploymentRepoRecord
	var insecureSkipTLS int64
	err := sc.Scan(&rec.ID, &rec.Name, &rec.RepoURL, &rec.DefaultBranch, &rec.CredentialID, &rec.CredentialName, &rec.AppUser, &insecureSkipTLS, &rec.CreatedAt, &rec.UpdatedAt)
	rec.InsecureSkipTLS = insecureSkipTLS != 0
	return rec, err
}

func (s *deploymentRepoStore) list(ctx context.Context) ([]deploymentRepoRecord, error) {
	if s == nil {
		return nil, errors.New("deployment repositories unavailable")
	}
	rows, err := s.conn(ctx).QueryContext(ctx,
		`SELECT `+deploymentRepoColumns+`
		 FROM deployment_repositories d LEFT JOIN credentials c ON c.id = d.credential_id
		 ORDER BY d.name, d.id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []deploymentRepoRecord{}
	for rows.Next() {
		rec, err := scanDeploymentRepo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *deploymentRepoStore) get(ctx context.Context, id string) (deploymentRepoRecord, error) {
	if s == nil {
		return deploymentRepoRecord{}, sql.ErrNoRows
	}
	row := s.conn(ctx).QueryRowContext(ctx,
		`SELECT `+deploymentRepoColumns+`
		 FROM deployment_repositories d LEFT JOIN credentials c ON c.id = d.credential_id
		 WHERE d.id = ?`, id)
	rec, err := scanDeploymentRepo(row)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, sql.ErrNoRows
	}
	return rec, err
}

func (s *deploymentRepoStore) create(ctx context.Context, in deploymentRepoInput) (deploymentRepoRecord, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	rec := deploymentRepoRecord{
		ID:              uuid.NewString(),
		Name:            in.Name,
		RepoURL:         in.RepoURL,
		DefaultBranch:   in.DefaultBranch,
		CredentialID:    in.CredentialID,
		AppUser:         in.AppUser,
		InsecureSkipTLS: in.InsecureSkipTLS,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	skipTLS := int64(0)
	if rec.InsecureSkipTLS {
		skipTLS = 1
	}
	_, err := s.conn(ctx).ExecContext(ctx,
		`INSERT INTO deployment_repositories (id, name, repo_url, default_branch, credential_id, app_user, insecure_skip_tls, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.Name, rec.RepoURL, rec.DefaultBranch, rec.CredentialID, rec.AppUser, skipTLS, rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		return rec, err
	}
	return s.get(ctx, rec.ID)
}

func (s *deploymentRepoStore) update(ctx context.Context, id string, in deploymentRepoInput) (deploymentRepoRecord, error) {
	rec, err := s.get(ctx, id)
	if err != nil {
		return rec, err
	}
	rec.Name = in.Name
	rec.RepoURL = in.RepoURL
	rec.DefaultBranch = in.DefaultBranch
	rec.CredentialID = in.CredentialID
	rec.AppUser = in.AppUser
	rec.InsecureSkipTLS = in.InsecureSkipTLS
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	skipTLS := int64(0)
	if rec.InsecureSkipTLS {
		skipTLS = 1
	}
	_, err = s.conn(ctx).ExecContext(ctx,
		`UPDATE deployment_repositories SET name=?, repo_url=?, default_branch=?, credential_id=?, app_user=?, insecure_skip_tls=?, updated_at=? WHERE id=?`,
		rec.Name, rec.RepoURL, rec.DefaultBranch, rec.CredentialID, rec.AppUser, skipTLS, rec.UpdatedAt, id)
	if err != nil {
		return rec, err
	}
	return s.get(ctx, id)
}

func (s *deploymentRepoStore) delete(ctx context.Context, id string) error {
	res, err := s.conn(ctx).ExecContext(ctx, `DELETE FROM deployment_repositories WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *deploymentRepoStore) exists(ctx context.Context, id string) (bool, error) {
	if s == nil || strings.TrimSpace(id) == "" {
		return false, nil
	}
	var one int
	err := s.conn(ctx).QueryRowContext(ctx, `SELECT 1 FROM deployment_repositories WHERE id=?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func validateDeploymentRepoInput(in deploymentRepoInput) (deploymentRepoInput, string) {
	in.Name = strings.TrimSpace(in.Name)
	in.RepoURL = strings.TrimSpace(in.RepoURL)
	in.DefaultBranch = strings.TrimSpace(in.DefaultBranch)
	in.CredentialID = strings.TrimSpace(in.CredentialID)
	in.AppUser = strings.TrimSpace(in.AppUser)
	in.InsecureSkipTLS = in.InsecureSkipTLS || in.SkipTLSVerify || in.SkipTLS
	if in.Name == "" || len(in.Name) > 255 {
		return in, "仓库名称不能为空且不超过 255 个字符"
	}
	if in.RepoURL == "" || len(in.RepoURL) > 1024 {
		return in, "仓库地址不能为空且不超过 1024 个字符"
	}
	if in.CredentialID == "" || len(in.CredentialID) > 64 {
		return in, "请选择 Git 凭据"
	}
	if in.AppUser == "" || !reStackAPIAppUser.MatchString(in.AppUser) {
		return in, "应用用户格式非法(仅支持字母/数字/下划线/连字符,且不能以数字/连字符开头)"
	}
	if len(in.DefaultBranch) > 255 {
		return in, "默认分支过长"
	}
	return in, ""
}

func writeDeploymentRepoError(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "deployment_repo_not_found", "部署仓库不存在")
		return
	}
	writeProjectError(w, err)
}

func makeListDeploymentReposHandler(store *deploymentRepoStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "部署仓库存储未初始化")
			return
		}
		items, err := store.list(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取部署仓库失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func deploymentRepoProbe(ctx context.Context, store *deploymentRepoStore, projects project.Service, v vault.Vault, repoURL, credentialID string) (string, error) {
	if projects == nil {
		return "", nil
	}
	res, err := projects.TestClone(ctx, repoURL, credentialID)
	if err != nil {
		return "", err
	}
	return res.DefaultBranch, nil
}

func makeCreateDeploymentRepoHandler(store *deploymentRepoStore, projects project.Service, v vault.Vault, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "部署仓库存储未初始化")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req deploymentRepoInput
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		in, msg := validateDeploymentRepoInput(req)
		if msg != "" {
			writeError(w, http.StatusBadRequest, "invalid_deployment_repo", msg)
			return
		}
		probeCtx := gitauth.WithInsecureSkipTLS(r.Context(), in.InsecureSkipTLS)
		probeBranch, err := deploymentRepoProbe(probeCtx, store, projects, v, in.RepoURL, in.CredentialID)
		if err != nil {
			writeProjectError(w, err)
			return
		}
		if in.DefaultBranch == "" {
			in.DefaultBranch = probeBranch
		}
		rec, err := store.create(r.Context(), in)
		if err != nil {
			if isForeignKeyErr(err) {
				writeError(w, http.StatusUnprocessableEntity, "credential_error", "凭据无效或无权限,无法访问该仓库")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal", "保存部署仓库失败")
			return
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor: auditActor, Action: "deployment_repo.create", TargetType: "deployment_repo", TargetID: rec.ID,
			Detail: map[string]any{"name": rec.Name, "repoUrl": rec.RepoURL, "appUser": rec.AppUser}, IP: clientIP(r),
		})
		writeJSON(w, http.StatusCreated, rec)
	}
}

func makeUpdateDeploymentRepoHandler(store *deploymentRepoStore, projects project.Service, v vault.Vault, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "部署仓库存储未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		current, err := store.get(r.Context(), id)
		if err != nil {
			writeDeploymentRepoError(w, err)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		var req deploymentRepoUpdateInput
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "请求体格式错误")
			return
		}
		in := deploymentRepoInput{
			Name: current.Name, RepoURL: current.RepoURL, DefaultBranch: current.DefaultBranch,
			CredentialID: current.CredentialID, AppUser: current.AppUser,
			InsecureSkipTLS: current.InsecureSkipTLS,
		}
		if req.Name != nil {
			in.Name = *req.Name
		}
		if req.RepoURL != nil {
			in.RepoURL = *req.RepoURL
		}
		if req.DefaultBranch != nil {
			in.DefaultBranch = *req.DefaultBranch
		}
		if req.CredentialID != nil {
			in.CredentialID = *req.CredentialID
		}
		if req.AppUser != nil {
			in.AppUser = *req.AppUser
		}
		if req.InsecureSkipTLS != nil {
			in.InsecureSkipTLS = *req.InsecureSkipTLS
		} else if req.SkipTLSVerify != nil {
			in.InsecureSkipTLS = *req.SkipTLSVerify
		} else if req.SkipTLS != nil {
			in.InsecureSkipTLS = *req.SkipTLS
		}
		in, msg := validateDeploymentRepoInput(in)
		if msg != "" {
			writeError(w, http.StatusBadRequest, "invalid_deployment_repo", msg)
			return
		}
		if in.RepoURL != current.RepoURL || in.CredentialID != current.CredentialID || in.InsecureSkipTLS != current.InsecureSkipTLS {
			probeCtx := gitauth.WithInsecureSkipTLS(r.Context(), in.InsecureSkipTLS)
			if probeBranch, err := deploymentRepoProbe(probeCtx, store, projects, v, in.RepoURL, in.CredentialID); err != nil {
				writeProjectError(w, err)
				return
			} else if in.DefaultBranch == "" {
				in.DefaultBranch = probeBranch
			}
		}
		rec, err := store.update(r.Context(), id, in)
		if err != nil {
			if isForeignKeyErr(err) {
				writeError(w, http.StatusUnprocessableEntity, "credential_error", "凭据无效或无权限,无法访问该仓库")
				return
			}
			writeDeploymentRepoError(w, err)
			return
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor: auditActor, Action: "deployment_repo.update", TargetType: "deployment_repo", TargetID: rec.ID,
			Detail: map[string]any{"name": rec.Name, "repoUrl": rec.RepoURL, "appUser": rec.AppUser}, IP: clientIP(r),
		})
		writeJSON(w, http.StatusOK, rec)
	}
}

func makeDeleteDeploymentRepoHandler(store *deploymentRepoStore, aud audit.Recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeError(w, http.StatusServiceUnavailable, "internal", "部署仓库存储未初始化")
			return
		}
		id := chi.URLParam(r, "id")
		rec, _ := store.get(r.Context(), id)
		if err := store.delete(r.Context(), id); err != nil {
			writeDeploymentRepoError(w, err)
			return
		}
		recordAudit(r.Context(), aud, audit.Entry{
			Actor: auditActor, Action: "deployment_repo.delete", TargetType: "deployment_repo", TargetID: id,
			Detail: map[string]any{"name": rec.Name}, IP: clientIP(r),
		})
		w.WriteHeader(http.StatusNoContent)
	}
}

type deploymentRepoFileReadError struct {
	Path string
	Err  error
}

func (e *deploymentRepoFileReadError) Error() string {
	return "deployment repository file read failed: " + e.Path
}
func (e *deploymentRepoFileReadError) Unwrap() error { return e.Err }

type deploymentRepoBatchReader interface {
	ReadFileContents(ctx context.Context, repoURL, username, token, ref string, paths []string) (map[string]deploymentRepoBlobDTO, string, error)
}

// readDeploymentRepoFilesContent fetches all requested files with one repo
// credential acquisition and, when supported by the reader, one clone/snapshot.
func readDeploymentRepoFilesContent(ctx context.Context, store *deploymentRepoStore, v vault.Vault, reader SourceReader, repoID string, filePaths []string) (map[string]deploymentRepoBlobDTO, error) {
	out := map[string]deploymentRepoBlobDTO{}
	if len(filePaths) == 0 {
		return out, nil
	}
	if store == nil || reader == nil {
		return nil, errors.New("deployment repository reader unavailable")
	}
	rec, err := store.get(ctx, repoID)
	if err != nil {
		return nil, err
	}
	cleanPaths := make([]string, 0, len(filePaths))
	seen := map[string]bool{}
	for _, raw := range filePaths {
		cleanPath, valid := cleanRelPath(raw)
		if !valid || cleanPath == "" {
			return nil, &deploymentRepoFileReadError{Path: raw, Err: errSourcePathNotFound}
		}
		if !seen[cleanPath] {
			seen[cleanPath] = true
			cleanPaths = append(cleanPaths, cleanPath)
		}
	}
	username, token, release, authErr := acquireRequestGitAuth(ctx, v, rec.CredentialID)
	if authErr != nil {
		return nil, authErr
	}
	defer release()
	readCtx := gitauth.WithInsecureSkipTLS(ctx, rec.InsecureSkipTLS)
	if batch, ok := reader.(deploymentRepoBatchReader); ok {
		blobs, _, batchErr := batch.ReadFileContents(readCtx, rec.RepoURL, username, token, rec.DefaultBranch, cleanPaths)
		if batchErr != nil {
			return nil, batchErr
		}
		return blobs, nil
	}
	for _, cleanPath := range cleanPaths {
		blob, readErr := reader.Blob(readCtx, rec.RepoURL, username, token, rec.DefaultBranch, cleanPath)
		if readErr != nil {
			return nil, &deploymentRepoFileReadError{Path: cleanPath, Err: readErr}
		}
		out[cleanPath] = deploymentRepoBlobDTO{
			Ref: rec.DefaultBranch, Path: cleanPath, Size: blob.Size, Binary: blob.Binary,
			Truncated: blob.Truncated, Content: blob.Content, Commit: blob.CommitSHA,
		}
	}
	return out, nil
}

// readDeploymentRepoFileContent reads a single repository-relative file using
// the deployment repository's stored credential and TLS verification option.
func readDeploymentRepoFileContent(ctx context.Context, store *deploymentRepoStore, v vault.Vault, reader SourceReader, repoID, filePath string) (deploymentRepoBlobDTO, error) {
	if store == nil || reader == nil {
		return deploymentRepoBlobDTO{}, errors.New("deployment repository reader unavailable")
	}
	rec, err := store.get(ctx, repoID)
	if err != nil {
		return deploymentRepoBlobDTO{}, err
	}
	cleanPath, valid := cleanRelPath(filePath)
	if !valid || cleanPath == "" {
		return deploymentRepoBlobDTO{}, errSourcePathNotFound
	}
	username, token, release, authErr := acquireRequestGitAuth(ctx, v, rec.CredentialID)
	if authErr != nil {
		return deploymentRepoBlobDTO{}, authErr
	}
	defer release()
	readCtx := gitauth.WithInsecureSkipTLS(ctx, rec.InsecureSkipTLS)
	blob, err := reader.Blob(readCtx, rec.RepoURL, username, token, rec.DefaultBranch, cleanPath)
	if err != nil {
		return deploymentRepoBlobDTO{}, err
	}
	return deploymentRepoBlobDTO{
		Ref: rec.DefaultBranch, Path: cleanPath, Size: blob.Size, Binary: blob.Binary,
		Truncated: blob.Truncated, Content: blob.Content, Commit: blob.CommitSHA,
	}, nil
}

// ─── deployment repo file tree / blob ──────────────────────────────────────

type deploymentRepoFileDTO struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size,omitempty"`
}

type deploymentRepoFilesDTO struct {
	Ref    string                  `json:"ref"`
	Commit string                  `json:"commit"`
	Files  []deploymentRepoFileDTO `json:"files"`
}

type deploymentRepoBlobDTO struct {
	Ref       string `json:"ref"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	Content   string `json:"content"`
	Commit    string `json:"commit"`
}

type deploymentRepoReaderDeps struct {
	store  *deploymentRepoStore
	vault  vault.Vault
	reader SourceReader
}

type deploymentRepoFilesLister interface {
	ListFiles(ctx context.Context, repoURL, username, token, ref string) ([]deploymentRepoFileDTO, string, error)
}

func resolveDeploymentRepoAccess(w http.ResponseWriter, r *http.Request, d deploymentRepoReaderDeps) (repo deploymentRepoRecord, ref, username, token string, release func(), ok bool) {
	if d.store == nil || d.reader == nil {
		writeError(w, http.StatusServiceUnavailable, "internal", "部署仓库文件读取服务未初始化")
		return deploymentRepoRecord{}, "", "", "", func() {}, false
	}
	id := chi.URLParam(r, "id")
	rec, err := d.store.get(r.Context(), id)
	if err != nil {
		writeDeploymentRepoError(w, err)
		return deploymentRepoRecord{}, "", "", "", func() {}, false
	}
	ref = strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = rec.DefaultBranch
	}
	username, token, release, authErr := acquireRequestGitAuth(r.Context(), d.vault, rec.CredentialID)
	if authErr != nil {
		// Let vault/project error mapping produce a clean response.
		writeProjectError(w, authErr)
		return deploymentRepoRecord{}, "", "", "", func() {}, false
	}
	return rec, ref, username, token, release, true
}

func listDeploymentRepoFilesViaReader(ctx context.Context, reader SourceReader, repoURL, username, token, ref string) ([]deploymentRepoFileDTO, string, error) {
	if lister, ok := reader.(deploymentRepoFilesLister); ok {
		return lister.ListFiles(ctx, repoURL, username, token, ref)
	}
	// Fallback for injected SourceReader fakes: recursively walk via Tree.
	files := []deploymentRepoFileDTO{}
	commit := ""
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		if depth > 8 {
			return nil
		}
		tree, err := reader.Tree(ctx, repoURL, username, token, ref, dir)
		if err != nil {
			return err
		}
		for _, entry := range tree.Entries {
			if entry.Type == "dir" {
				if entry.Name == ".git" {
					continue
				}
				if err := walk(entry.Path, depth+1); err != nil {
					return err
				}
				continue
			}
			size := int64(0)
			if entry.Size != nil {
				size = *entry.Size
			}
			files = append(files, deploymentRepoFileDTO{Path: entry.Path, Name: entry.Name, Size: size})
			if len(files) >= 5000 {
				return nil
			}
		}
		return nil
	}
	if err := walk("", 0); err != nil {
		return nil, "", err
	}
	return files, commit, nil
}

func makeDeploymentRepoFilesHandler(d deploymentRepoReaderDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec, ref, username, token, release, ok := resolveDeploymentRepoAccess(w, r, d)
		if !ok {
			return
		}
		defer release()
		ctx := gitauth.WithInsecureSkipTLS(r.Context(), rec.InsecureSkipTLS)
		files, commit, err := listDeploymentRepoFilesViaReader(ctx, d.reader, rec.RepoURL, username, token, ref)
		if err != nil {
			if errors.Is(err, errSourceCloneFailed) {
				writeError(w, http.StatusBadGateway, "repo_unreachable", "仓库克隆失败,请检查仓库地址与凭据")
				return
			}
			writeError(w, http.StatusBadGateway, "repo_unreachable", "读取仓库文件树失败")
			return
		}
		writeJSON(w, http.StatusOK, deploymentRepoFilesDTO{Ref: ref, Commit: commit, Files: files})
	}
}

func makeDeploymentRepoBlobHandler(d deploymentRepoReaderDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec, ref, username, token, release, ok := resolveDeploymentRepoAccess(w, r, d)
		if !ok {
			return
		}
		defer release()
		cleanPath, valid := cleanRelPath(r.URL.Query().Get("path"))
		if !valid || cleanPath == "" {
			writeError(w, http.StatusBadRequest, "invalid_path", "文件路径非法")
			return
		}
		ctx := gitauth.WithInsecureSkipTLS(r.Context(), rec.InsecureSkipTLS)
		blob, err := d.reader.Blob(ctx, rec.RepoURL, username, token, ref, cleanPath)
		if err != nil {
			if errors.Is(err, errSourcePathNotFound) {
				writeError(w, http.StatusNotFound, "path_not_found", "文件不存在")
				return
			}
			writeError(w, http.StatusBadGateway, "repo_unreachable", "读取仓库文件失败")
			return
		}
		writeJSON(w, http.StatusOK, deploymentRepoBlobDTO{
			Ref: ref, Path: cleanPath, Size: blob.Size, Binary: blob.Binary,
			Truncated: blob.Truncated, Content: blob.Content, Commit: blob.CommitSHA,
		})
	}
}

// conn resolves the caller's per-tenant database for the current request,
// falling back to the master connection when ctx carries no tenant store
// (background jobs and legacy single-administrator sessions).
func (s *deploymentRepoStore) conn(ctx context.Context) *sql.DB {
	return tenantdb.Select(ctx, s.db)
}
