package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/huangchengsir/pipewright/internal/pipeline"
)

func TestImageTagVariableExpansion(t *testing.T) {
	at := time.Date(2026, 10, 13, 1, 5, 7, 0, time.UTC)
	if got, err := expandImageTag("${TAG}", "abc1234", at, "v1.2.3"); err != nil || got != "v1.2.3" {
		t.Fatalf("TAG expansion: %q %v", got, err)
	}
	if got, err := expandImageTag("${TAG}-${COMMIT_SHA}-${DATE:yyyyMMdd}", "abc1234", at, "v1.2.3"); err != nil || got != "v1.2.3-abc1234-20261013" {
		t.Fatalf("combined expansion: %q %v", got, err)
	}
	if _, err := expandImageTag("${TAG}", "abc1234", at); err == nil {
		t.Fatal("missing TAG must fail")
	}
}

func TestCheckImageUsesTriggerTagAndLatestTagFallback(t *testing.T) {
	const body = `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[]}`
	sum := sha256.Sum256([]byte(body))
	digest := "sha256:" + hex.EncodeToString(sum[:])
	var mu sync.Mutex
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if !strings.HasPrefix(r.URL.Path, "/v2/team/app/manifests/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Docker-Content-Digest", digest)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	d := &pushTestDriver{}
	b, r := pushFixture(d, "")
	cfg := map[string]any{"registry": server.URL, "imageName": "team/app", "tag": "${TAG}"}
	stage := pipeline.Stage{ID: "check-stage", Name: "检查镜像", Jobs: []pipeline.Job{{ID: "check", Name: "检查镜像", Type: "check_image", Config: cfg}}}

	r.Trigger.Tag = "release-2026"
	rep := newPushReport()
	if err := NewStageExecutor(b, nil)(context.Background(), r, stage, rep); err != nil {
		t.Fatal(err, rep.logs)
	}
	if len(rep.arts) != 1 || metadataString(rep.arts[0], "tag") != "release-2026" || rep.arts[0].Reference != strings.TrimPrefix(server.URL, "http://")+"/team/app:release-2026" {
		t.Fatalf("trigger tag not used: %+v %v", rep.arts, rep.logs)
	}
	mu.Lock()
	if len(paths) == 0 || paths[0] != "/v2/team/app/manifests/release-2026" {
		t.Fatalf("manifest path = %v", paths)
	}
	paths = nil
	mu.Unlock()

	// Empty trigger tag falls back to the repository's last tag.
	r.Trigger.Tag = ""
	b.latestTag = func(context.Context, string, string, string) (string, error) { return "v9.9.9", nil }
	rep = newPushReport()
	if err := NewStageExecutor(b, nil)(context.Background(), r, stage, rep); err != nil {
		t.Fatal(err, rep.logs)
	}
	if len(rep.arts) != 1 || metadataString(rep.arts[0], "tag") != "v9.9.9" || rep.arts[0].Reference != strings.TrimPrefix(server.URL, "http://")+"/team/app:v9.9.9" {
		t.Fatalf("latest tag fallback not used: %+v %v", rep.arts, rep.logs)
	}
	mu.Lock()
	if len(paths) == 0 || paths[0] != "/v2/team/app/manifests/v9.9.9" {
		t.Fatalf("manifest path = %v", paths)
	}
	mu.Unlock()

	// Resolver failure fails only when ${TAG} is actually referenced.
	b.latestTag = func(context.Context, string, string, string) (string, error) { return "", errors.New("none") }
	rep = newPushReport()
	if err := NewStageExecutor(b, nil)(context.Background(), r, stage, rep); !errors.Is(err, ErrBuildFailed) || len(rep.arts) != 0 {
		t.Fatalf("missing latest tag err=%v arts=%v", err, rep.arts)
	}
	literal := map[string]any{"registry": server.URL, "imageName": "team/app", "tag": "v1"}
	stage.Jobs[0].Config = literal
	rep = newPushReport()
	if err := NewStageExecutor(b, nil)(context.Background(), r, stage, rep); err != nil || len(rep.arts) != 1 || metadataString(rep.arts[0], "tag") != "v1" {
		t.Fatalf("literal tag must not resolve latest: err=%v arts=%v logs=%v", err, rep.arts, rep.logs)
	}
}
