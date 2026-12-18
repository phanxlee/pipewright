package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/huangchengsir/pipewright/internal/run"
	"github.com/huangchengsir/pipewright/internal/target"
)

const stackComposeFixture = `services:
  app:
    image: reg.invalid/deploy/app:old
    ports:
      - "8080:80"
  redis:
    image: redis:7
`

func stackArtifact(repository, imageName, tag string) run.Artifact {
	return run.Artifact{
		Name:      "app",
		Type:      run.ArtifactImage,
		Reference: repository + ":" + tag,
		Metadata: map[string]any{
			"pushed": true, "digestRepository": repository, "digest": "sha256:" + strings.Repeat("a", 64),
			"tag": tag, "imageName": imageName,
		},
	}
}

func stackClosure(home string, yamlPath string) func(string, []string) (*target.ExecResult, error) {
	return func(_ string, cmd []string) (*target.ExecResult, error) {
		if len(cmd) == 3 && cmd[0] == "sh" && cmd[1] == "-c" && strings.Contains(cmd[2], "HOME") {
			return &target.ExecResult{ExitCode: 0, Stdout: home}, nil
		}
		if len(cmd) == 2 && cmd[0] == "cat" && cmd[1] == yamlPath {
			return &target.ExecResult{ExitCode: 0, Stdout: stackComposeFixture}, nil
		}
		return &target.ExecResult{ExitCode: 0}, nil
	}
}

func TestDockerStackDeployUpdatesYAMLAndRunsSwitchScriptInsteadOfDefaultDeploy(t *testing.T) {
	const yamlPath = "/home/deploy/stack/app/compose.yaml"
	tgt := &stubTarget{execFn: stackClosure("/home/deploy", yamlPath)}
	srv := seedServer(t, tgt, "stack-1")
	a := stackArtifact("reg.invalid/deploy/app", "deploy/app", "v2")
	s := &service{targets: tgt}
	res := s.deployDockerStackOne(context.Background(), srv, a, map[string]string{
		"deployUsername": "deploy",
		"restartCommand": "docker stack ps app\nfree -m",
	}, nil, time.Now().UTC())
	if res.Status != run.TargetSuccess {
		t.Fatalf("result = %+v", res)
	}
	body, ok := tgt.uploads[yamlPath]
	if !ok {
		t.Fatalf("stack yaml not uploaded: %+v", tgt.uploads)
	}
	text := string(body)
	if !strings.Contains(text, "image: reg.invalid/deploy/app:v2") || !strings.Contains(text, "image: redis:7") || strings.Contains(text, "reg.invalid/deploy/app:old") {
		t.Fatalf("updated yaml wrong:\n%s", text)
	}
	if hasCmd(tgt.calls, "docker", "stack", "deploy") {
		t.Fatalf("switch script must replace default docker stack deploy: %v", tgt.calls)
	}
	if hasCmd(tgt.calls, "docker", "pull") || hasCmd(tgt.calls, "docker", "run") {
		t.Fatalf("stack deploy must not use pull/run: %v", tgt.calls)
	}
	if len(tgt.uploads) != 1 {
		t.Fatalf("switch script must not be uploaded as temp file: %v", tgt.uploads)
	}
	foundPipe := false
	for _, cmd := range tgt.calls {
		if len(cmd) == 3 && cmd[0] == "sh" && cmd[1] == "-c" &&
			strings.Contains(cmd[2], "/home/deploy/stack/app") &&
			strings.Contains(cmd[2], " || exit 1") &&
			strings.Contains(cmd[2], "docker stack ps app") &&
			strings.Contains(cmd[2], "free -m") &&
			strings.HasSuffix(cmd[2], "| sh -s") {
			foundPipe = true
		}
	}
	if !foundPipe {
		t.Fatalf("multi-line switch script not piped to target shell: %v", tgt.calls)
	}
}

func TestDockerStackDeployRunsAsConfiguredUserAndCustomPath(t *testing.T) {
	const yamlPath = "/root/alice/stacks/app/compose.yaml"
	tgt := &stubTarget{execFn: stackClosure("/root", yamlPath)}
	srv := seedServer(t, tgt, "stack-root")
	srv.User = "root"
	a := stackArtifact("reg.invalid/alice/app", "alice/app", "v3")
	s := &service{targets: tgt}
	res := s.deployDockerStackOne(context.Background(), srv, a, map[string]string{
		"deployUsername": "alice",
		"stackYamlPath":  "/root/alice/stacks/<app_path>/compose.yaml",
		"restartCommand": "echo switched",
	}, nil, time.Now().UTC())
	if res.Status != run.TargetSuccess {
		t.Fatalf("result = %+v", res)
	}
	if _, ok := tgt.uploads[yamlPath]; !ok {
		t.Fatalf("custom yaml path not used: %+v", tgt.uploads)
	}
	if hasCmd(tgt.calls, "docker", "stack", "deploy") {
		t.Fatalf("switch script must replace default docker stack deploy: %v", tgt.calls)
	}
	if len(tgt.uploads) != 1 {
		t.Fatalf("switch script must not be uploaded as temp file: %v", tgt.uploads)
	}
	foundPipe := false
	for _, cmd := range tgt.calls {
		if len(cmd) == 3 && cmd[0] == "sh" && cmd[1] == "-c" &&
			strings.Contains(cmd[2], "/root/alice/stacks/app") &&
			strings.Contains(cmd[2], " || exit 1") &&
			strings.Contains(cmd[2], "echo switched") &&
			strings.HasSuffix(cmd[2], "| sudo -n -i -u alice -- sh -s") {
			foundPipe = true
		}
	}
	if !foundPipe {
		t.Fatalf("switch script not piped to target user shell: %v", tgt.calls)
	}
}

func hasExactCmd(calls [][]string, want []string) bool {
	for _, cmd := range calls {
		if len(cmd) != len(want) {
			continue
		}
		ok := true
		for i := range want {
			if cmd[i] != want[i] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestDockerStackRecoveryProofKindUsesCommandSemantics(t *testing.T) {
	if got := deploymentProofKind(map[string]string{DockerStackModeKey: "true"}, run.ArtifactImage); got != "command" {
		t.Fatalf("docker stack proof kind = %q, want command", got)
	}
	if got := deploymentProofKind(map[string]string{}, run.ArtifactImage); got != run.ArtifactImage {
		t.Fatalf("ordinary image proof kind = %q", got)
	}
}

func TestDockerStackDeployDefaultPathUsesTargetUserHome(t *testing.T) {
	const yamlPath = "/home/alice/stack/app/compose.yaml"
	tgt := &stubTarget{execFn: func(_ string, cmd []string) (*target.ExecResult, error) {
		if len(cmd) == 9 && strings.Join(cmd[:8], " ") == "sudo -n -i -u alice -- sh -c" && strings.Contains(cmd[8], "HOME") {
			return &target.ExecResult{ExitCode: 0, Stdout: "/home/alice\n"}, nil
		}
		if len(cmd) == 2 && cmd[0] == "cat" && cmd[1] == yamlPath {
			return &target.ExecResult{ExitCode: 0, Stdout: strings.ReplaceAll(stackComposeFixture, "reg.invalid/deploy/app", "reg.invalid/alice/app")}, nil
		}
		return &target.ExecResult{ExitCode: 0}, nil
	}}
	srv := seedServer(t, tgt, "stack-home")
	srv.User = "root"
	s := &service{targets: tgt}
	res := s.deployDockerStackOne(context.Background(), srv, stackArtifact("reg.invalid/alice/app", "alice/app", "v6"), map[string]string{
		"deployUsername": "alice",
	}, nil, time.Now().UTC())
	if res.Status != run.TargetSuccess {
		t.Fatalf("result = %+v", res)
	}
	if _, ok := tgt.uploads[yamlPath]; !ok {
		t.Fatalf("default path did not use deploy user's HOME: uploads=%v", tgt.uploads)
	}
	if !hasExactCmd(tgt.calls, []string{"sudo", "-n", "-i", "-u", "alice", "--", "docker", "stack", "deploy", "-c", yamlPath, "app"}) {
		t.Fatalf("missing sudo -i stack deploy command: %v", tgt.calls)
	}
}

func TestDockerStackDeployRejectsMissingUsernameAndUnknownImageBeforeRemoteWrite(t *testing.T) {
	tgt := &stubTarget{}
	srv := seedServer(t, tgt, "stack-1")
	s := &service{targets: tgt}
	a := stackArtifact("reg.invalid/alice/app", "alice/app", "v2")
	if res := s.deployDockerStackOne(context.Background(), srv, a, map[string]string{}, nil, time.Now().UTC()); res.Status != run.TargetFailed || len(tgt.calls) != 0 {
		t.Fatalf("missing username reached remote: %+v calls=%v", res, tgt.calls)
	}
	// No matching service image and more than one service image -> fail without overwriting yaml.
	const yamlPath = "/home/deploy/stack/app/compose.yaml"
	tgt = &stubTarget{execFn: stackClosure("/home/deploy", yamlPath)}
	srv = seedServer(t, tgt, "stack-2")
	if res := s.deployDockerStackOne(context.Background(), srv, stackArtifact("other.invalid/repo", "deploy/app", "v2"), map[string]string{"deployUsername": "deploy"}, nil, time.Now().UTC()); res.Status != run.TargetFailed || len(tgt.uploads) != 0 {
		t.Fatalf("unmatched image must fail before write: %+v uploads=%v", res, tgt.uploads)
	}
}

func TestDeployForStageDockerStackUsesCheckedImageWithoutPullOrRun(t *testing.T) {
	db := testDB(t)
	rsvc := run.New(db)
	const yamlPath = "/home/deploy/stack/app/compose.yaml"
	tgt := &stubTarget{execFn: stackClosure("/home/deploy", yamlPath)}
	srv := seedServer(t, tgt, "stack-stage")
	runID, _ := seedSuccessRunWithArtifact(t, db, rsvc, run.ArtifactImage, "reg.invalid/deploy/app:v5")

	res, err := New(tgt, rsvc).DeployForStage(context.Background(), runID, []string{srv.ID}, map[string]string{
		DockerStackModeKey: "true", "artifactType": "image", "deployUsername": "deploy",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Status != run.TargetSuccess {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(string(tgt.uploads[yamlPath]), "image: reg.invalid/deploy/app:v5") {
		t.Fatalf("yaml not updated: %s", tgt.uploads[yamlPath])
	}
	if hasCmd(tgt.calls, "docker", "pull") || hasCmd(tgt.calls, "docker", "run") {
		t.Fatalf("stack deploy must not pull/run containers: %v", tgt.calls)
	}
	if !hasCmd(tgt.calls, "docker", "stack", "deploy", "-c", yamlPath, "app") {
		t.Fatalf("missing stack deploy: %v", tgt.calls)
	}
}
