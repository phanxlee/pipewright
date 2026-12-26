package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDeploymentRepositoriesCRUDAndFiles(t *testing.T) {
	repoURL := makeBareSourceRepo(t, map[string]string{
		"templates/app.yaml":              "services:\n  app:\n    image: nginx:1\n",
		"scripts/deploy.sh":               "#!/bin/sh\necho deploy\n",
		"scripts/start.sh":                "#!/bin/sh\necho start\n",
		"scripts/stop.sh":                 "#!/bin/sh\necho stop\n",
		"deep/nested/config/template.yml": "services: {}\n",
		"README.md":                       "# repo\n",
	})
	srv, clientHTTP, csrf := setupServerAPI(t, stubDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")

	body, _ := json.Marshal(map[string]any{
		"name": "deploy-repo", "repoUrl": repoURL, "credentialId": credID,
		"appUser": "commuser", "defaultBranch": "main",
	})
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/deployment-repositories", csrf, string(body))
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status=%d: %s", resp.StatusCode, raw)
	}
	var created deploymentRepoRecord
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("unmarshal create: %v: %s", err, raw)
	}
	if created.ID == "" || created.Name != "deploy-repo" || created.AppUser != "commuser" || created.DefaultBranch != "main" || created.CredentialName == "" {
		t.Fatalf("created repo wrong: %+v", created)
	}

	// 列表返回独立表记录。
	resp, _ = clientHTTP.Get(srv.URL + "/api/deployment-repositories")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status=%d: %s", resp.StatusCode, raw)
	}
	var list struct {
		Items []deploymentRepoRecord `json:"items"`
	}
	_ = json.Unmarshal(raw, &list)
	if len(list.Items) != 1 || list.Items[0].ID != created.ID {
		t.Fatalf("list wrong: %+v", list)
	}

	// 文件树与单文件读取(含 commit hash)。
	resp, _ = clientHTTP.Get(srv.URL + "/api/deployment-repositories/" + created.ID + "/files")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("files status=%d: %s", resp.StatusCode, raw)
	}
	var files deploymentRepoFilesDTO
	if err := json.Unmarshal(raw, &files); err != nil {
		t.Fatalf("unmarshal files: %v: %s", err, raw)
	}
	if files.Ref != "main" || files.Commit == "" {
		t.Fatalf("files ref/commit wrong: %+v", files)
	}
	paths := map[string]bool{}
	for _, f := range files.Files {
		paths[f.Path] = true
	}
	for _, want := range []string{"templates/app.yaml", "deep/nested/config/template.yml", "scripts/deploy.sh", "scripts/start.sh", "scripts/stop.sh"} {
		if !paths[want] {
			t.Fatalf("file tree missing %q: %+v", want, files.Files)
		}
	}
	if paths[".git/config"] {
		t.Fatalf("file tree must skip .git: %+v", files.Files)
	}

	resp, _ = clientHTTP.Get(srv.URL + "/api/deployment-repositories/" + created.ID + "/blob?path=templates/app.yaml")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("blob status=%d: %s", resp.StatusCode, raw)
	}
	var blob deploymentRepoBlobDTO
	_ = json.Unmarshal(raw, &blob)
	if !strings.Contains(blob.Content, "nginx:1") || blob.Commit == "" || blob.Path != "templates/app.yaml" {
		t.Fatalf("blob wrong: %+v", blob)
	}

	// 更新与删除。
	upd, _ := json.Marshal(map[string]any{"name": "deploy-repo-v2", "appUser": "deployer"})
	resp = doJSON(t, clientHTTP, http.MethodPut, srv.URL+"/api/deployment-repositories/"+created.ID, csrf, string(upd))
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var updated deploymentRepoRecord
	_ = json.Unmarshal(raw, &updated)
	if resp.StatusCode != http.StatusOK || updated.Name != "deploy-repo-v2" || updated.AppUser != "deployer" || updated.RepoURL != repoURL {
		t.Fatalf("update wrong: status=%d out=%+v raw=%s", resp.StatusCode, updated, raw)
	}

	resp = doJSON(t, clientHTTP, http.MethodDelete, srv.URL+"/api/deployment-repositories/"+created.ID, csrf, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status=%d, want 204", resp.StatusCode)
	}
	resp, _ = clientHTTP.Get(srv.URL + "/api/deployment-repositories")
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	list.Items = nil
	_ = json.Unmarshal(raw, &list)
	if len(list.Items) != 0 {
		t.Fatalf("list after delete not empty: %+v", list)
	}
}

func TestStackServicesPersistDeploymentSourceAndScripts(t *testing.T) {
	withFakeStackAPIEngine(t, &fakeStackAPIEngine{}, "127.0.0.1:2375")
	srv, clientHTTP, csrf := setupServerAPI(t, &stackServiceDialer{})
	credID := newSSHCredAPI(t, clientHTTP, srv.URL, csrf, "pw")
	serverID := createTypedServerAPI(t, clientHTTP, srv.URL, csrf, credID, "stack", "commuser")
	body, _ := json.Marshal(map[string]any{
		"name": "deploy-repo", "repoUrl": "https://example.com/ops.git", "credentialId": credID,
		"appUser": "commuser", "defaultBranch": "main",
	})
	resp := doJSON(t, clientHTTP, http.MethodPost, srv.URL+"/api/deployment-repositories", csrf, string(body))
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var repo deploymentRepoRecord
	_ = json.Unmarshal(raw, &repo)
	if resp.StatusCode != http.StatusCreated || repo.ID == "" {
		t.Fatalf("create deployment repo failed: %d %s", resp.StatusCode, raw)
	}

	code, rec, raw := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "comm-app", "template": "services:\n  app:\n    image: nginx:1\n",
		"serverId": serverID, "deployScript": "deploy.sh", "replicas": "2",
		"deployRepoId": repo.ID, "templateMode": "read", "templatePath": "templates/app.yaml",
		"templateCommit": "abc123456", "scriptPaths": []string{"scripts/deploy.sh"},
	})
	if code != http.StatusCreated || rec.DeployRepoID != repo.ID || rec.TemplateMode != "read" ||
		rec.TemplatePath != "templates/app.yaml" || rec.TemplateCommit != "abc123456" ||
		len(rec.ScriptPaths) != 1 || rec.ScriptPaths[0] != "scripts/deploy.sh" {
		t.Fatalf("created stack service new fields wrong: status=%d out=%+v raw=%s", code, rec, raw)
	}
	if code, _, bad := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "bad-pair", "template": "services: {}", "serverId": serverID,
		"deployScript": "start.sh/stop.sh", "deployRepoId": repo.ID,
		"scriptPaths": []string{"scripts/start.sh"},
	}); code != http.StatusBadRequest {
		t.Fatalf("start/stop requiring both scripts should reject: %d %s", code, bad)
	}
	if code, _, bad := createStackServiceAPI(t, clientHTTP, srv.URL, csrf, map[string]any{
		"name": "bad-repo", "template": "services: {}", "serverId": serverID,
		"deployScript": "deploy.sh", "deployRepoId": "missing-repo",
		"scriptPaths": []string{"scripts/deploy.sh"},
	}); code != http.StatusBadRequest {
		t.Fatalf("missing deployment repo should reject: %d %s", code, bad)
	}
}
