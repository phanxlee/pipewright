package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/huangchengsir/pipewright/internal/pipeline"
	"github.com/huangchengsir/pipewright/internal/run"
)

func TestCheckImageRegistryExistence(t *testing.T) {
	const body = `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[]}`
	sum := sha256.Sum256([]byte(body))
	digest := "sha256:" + hex.EncodeToString(sum[:])
	var authOK *bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authOK != nil {
			user, pass, ok := r.BasicAuth()
			*authOK = ok && user == "node-user" && pass == "node-password"
			if !*authOK {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		if r.URL.Path != "/v2/team/app/manifests/prod" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Docker-Content-Digest", digest)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	d := &pushTestDriver{}
	b, r := pushFixture(d, "")
	cfg := map[string]any{"registry": server.URL, "imageName": "team/app", "tag": "prod"}
	stage := pipeline.Stage{ID: "check-stage", Name: "检查镜像", Jobs: []pipeline.Job{{ID: "check", Name: "检查镜像", Type: "check_image", Config: cfg}}}
	rep := newPushReport()
	if err := NewStageExecutor(b, nil)(context.Background(), r, stage, rep); err != nil {
		t.Fatal(err, rep.logs)
	}
	if rep.done["check"] != run.StepSuccess || len(rep.arts) != 1 {
		t.Fatalf("done=%v arts=%v", rep.done, rep.arts)
	}
	art := rep.arts[0]
	if art.Type != run.ArtifactImage || art.Reference != strings.TrimPrefix(server.URL, "http://")+"/team/app:prod" {
		t.Fatalf("artifact=%+v", art)
	}
	if metadataString(art, "digest") != digest || metadataString(art, "digestRepository") != strings.TrimPrefix(server.URL, "http://")+"/team/app" || metadataString(art, "tag") != "prod" || metadataString(art, "imageName") != "team/app" || art.Metadata["pushed"] != true || art.Metadata[registryCheckedKey] != true {
		t.Fatalf("metadata=%v", art.Metadata)
	}
	if metadataString(art, "sourceStageId") != "check-stage" || metadataString(art, "sourceJobId") != "check" {
		t.Fatalf("source metadata=%v", art.Metadata)
	}
	if len(d.calls) != 0 {
		t.Fatalf("registry check must not invoke container CLI: %v", d.calls)
	}
	if !strings.Contains(strings.Join(rep.logs, "\n"), "image exists: "+art.Reference) {
		t.Fatalf("missing success log: %v", rep.logs)
	}

	// credentialId is resolved from the vault and sent as Basic auth for private registries.
	ok := false
	authOK = &ok
	cfg["credentialId"] = "node-cred"
	rep = newPushReport()
	if err := NewStageExecutor(b, nil)(context.Background(), r, stage, rep); err != nil || !ok {
		t.Fatalf("credential auth failed: err=%v ok=%v logs=%v", err, ok, rep.logs)
	}
	if strings.Contains(strings.Join(rep.logs, "\n"), "node-password") {
		t.Fatal("registry password leaked into logs")
	}

	// Missing tag fails the task and emits no artifact.
	missingCfg := map[string]any{"registry": server.URL, "imageName": "team/app", "tag": "missing"}
	missingStage := pipeline.Stage{ID: "check-stage", Name: "检查镜像", Jobs: []pipeline.Job{{ID: "check", Name: "检查镜像", Type: "check_image", Config: missingCfg}}}
	rep = newPushReport()
	err := NewStageExecutor(b, nil)(context.Background(), r, missingStage, rep)
	if !errors.Is(err, ErrBuildFailed) || rep.done["check"] != run.StepFailed || len(rep.arts) != 0 {
		t.Fatalf("missing image err=%v done=%v arts=%v", err, rep.done, rep.arts)
	}

	// Invalid configuration fails before touching the network or emitting artifacts.
	badCfg := map[string]any{"registry": "reg.invalid", "imageName": "Bad/Name", "tag": "prod"}
	badStage := pipeline.Stage{ID: "check-stage", Name: "检查镜像", Jobs: []pipeline.Job{{ID: "check", Name: "检查镜像", Type: "check_image", Config: badCfg}}}
	rep = newPushReport()
	err = NewStageExecutor(b, nil)(context.Background(), r, badStage, rep)
	if !errors.Is(err, ErrBuildFailed) || rep.done["check"] != run.StepFailed || len(rep.arts) != 0 {
		t.Fatalf("invalid config err=%v done=%v arts=%v", err, rep.done, rep.arts)
	}
}
