package build

import (
	"context"
	"testing"

	"github.com/huangchengsir/pipewright/internal/deploy"
	"github.com/huangchengsir/pipewright/internal/pipeline"
)

func TestRunDeployJobDockerStackForcesImageModeAndPassesStackConfig(t *testing.T) {
	dep := &stubStageDeployer{}
	b := &Builder{deployer: dep}
	rep := &fakeReporter{}
	job := pipeline.Job{ID: "stack", Name: "部署Docker STACK服务", Type: "deploy_docker_stack", Config: map[string]any{
		"serverId":       "server",
		"artifactType":   "archive",
		"containerName":  "ignored",
		"ports":          "8080:80",
		"runArgs":        "-e SECRET=ignored",
		"deployUsername": "alice",
		"stackYamlPath":  "~/<username>/stack/<app_path>/compose.yaml",
		"restartCommand": "docker stack ps app\nfree -m",
	}}
	if err := b.runDeployJob(context.Background(), rep, job, "run", nil); err != nil {
		t.Fatal(err)
	}
	if dep.gotCfg["artifactType"] != "image" || dep.gotCfg[deploy.DockerStackModeKey] != "true" {
		t.Fatalf("stack mode not injected: %+v", dep.gotCfg)
	}
	if dep.gotCfg["deployUsername"] != "alice" || dep.gotCfg["stackYamlPath"] != "~/<username>/stack/<app_path>/compose.yaml" {
		t.Fatalf("stack config lost: %+v", dep.gotCfg)
	}
	if dep.gotCfg["restartCommand"] != "docker stack ps app\nfree -m" {
		t.Fatalf("switch command lost: %+v", dep.gotCfg)
	}
	for _, key := range []string{"containerName", "ports", "runArgs"} {
		if _, ok := dep.gotCfg[key]; ok {
			t.Fatalf("obsolete %s must not reach docker stack deploy: %+v", key, dep.gotCfg)
		}
	}
}

func TestIsDockerStackDeployJob(t *testing.T) {
	if !isDockerStackDeployJob("deploy_docker_stack") || isDockerStackDeployJob("deploy_ssh_tag_image") || !isDeployJob("deploy_docker_stack") {
		t.Fatal("docker stack job classifier mismatch")
	}
}
