package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/huangchengsir/pipewright/internal/run"
)

func TestTagImageDeploymentUsesRepositoryAndTag(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, strategy := range []string{"rolling", "canary", "blue_green"} {
		t.Run(strategy, func(t *testing.T) {
			tgt := &stubTarget{}
			srv := seedServer(t, tgt, "web-1")
			s := &service{targets: tgt}
			a := run.Artifact{Name: "app", Reference: "reg.invalid/ns/app:stable", Metadata: map[string]any{
				"pushed": true, "digestRepository": "reg.invalid/ns/app", "digest": digest, "tag": "stable",
			}}
			cfg := map[string]string{ImageTagModeKey: "true", "containerName": "svc", "ports": "8080:80", "runArgs": "-e K=V"}
			st, message, ok := s.stageImageOne(context.Background(), srv, a, cfg)
			if !ok {
				t.Fatal(message)
			}
			res := s.activateImageOne(context.Background(), srv, a, nil, st, time.Now(), strategy)
			if res.Status != run.TargetSuccess {
				t.Fatal(res)
			}
			ref := "reg.invalid/ns/app@stable"
			if !hasCmd(tgt.calls, "docker", "pull", ref) {
				t.Fatalf("missing tag pull command: %v", tgt.calls)
			}
			cmd := runCmd(tgt.calls)
			if len(cmd) == 0 || cmd[len(cmd)-1] != ref {
				t.Fatalf("docker run must use repository@tag: %v", cmd)
			}
			joined := strings.Join(cmd, " ")
			if !strings.Contains(joined, "--name svc") || !strings.Contains(joined, "-p 8080:80") || !strings.Contains(joined, "-e K=V") {
				t.Fatalf("run args lost: %v", cmd)
			}
			if hasCmd(tgt.calls, "docker", "pull", "reg.invalid/ns/app@"+digest) {
				t.Fatal("tag deployment must not pull digest")
			}
		})
	}
}

func TestTagImageDeploymentMetadataTagWinsAndMissingTagFails(t *testing.T) {
	tgt := &stubTarget{}
	srv := seedServer(t, tgt, "web-1")
	s := &service{targets: tgt}
	a := run.Artifact{Reference: "reg.invalid/ns/app:other", Metadata: map[string]any{"digestRepository": "reg.invalid/ns/app", "tag": "from-check"}}
	st, message, ok := s.stageImageOne(context.Background(), srv, a, map[string]string{ImageTagModeKey: "true"})
	if !ok {
		t.Fatal(message)
	}
	if st.ref != "reg.invalid/ns/app@from-check" {
		t.Fatalf("tag metadata not used: %q", st.ref)
	}
	if !hasCmd(tgt.calls, "docker", "pull", "reg.invalid/ns/app@from-check") {
		t.Fatalf("missing pull: %v", tgt.calls)
	}

	badTarget := &stubTarget{}
	badServer := seedServer(t, badTarget, "web-2")
	a = run.Artifact{Reference: "reg.invalid/ns/app@sha256:" + strings.Repeat("a", 64), Metadata: map[string]any{"digestRepository": "reg.invalid/ns/app"}}
	if _, _, ok := s.stageImageOne(context.Background(), badServer, a, map[string]string{ImageTagModeKey: "true"}); ok || len(badTarget.calls) != 0 {
		t.Fatalf("missing tag reached remote: %v", badTarget.calls)
	}
}

func TestTagImageDeploymentFallbackTagFromReference(t *testing.T) {
	tgt := &stubTarget{}
	srv := seedServer(t, tgt, "web-1")
	s := &service{targets: tgt}
	a := run.Artifact{Reference: "reg.invalid/ns/app:v1.2.3", Metadata: map[string]any{"digestRepository": "reg.invalid/ns/app"}}
	st, message, ok := s.stageImageOne(context.Background(), srv, a, map[string]string{ImageTagModeKey: "true"})
	if !ok || st.ref != "reg.invalid/ns/app@v1.2.3" {
		t.Fatalf("fallback ref = %q, ok=%v, msg=%q", st.ref, ok, message)
	}
}
