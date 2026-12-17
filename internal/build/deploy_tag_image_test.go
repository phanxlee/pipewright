package build

import (
	"context"
	"testing"

	"github.com/huangchengsir/pipewright/internal/deploy"
	"github.com/huangchengsir/pipewright/internal/pipeline"
)

func TestRunDeployJobTagImageForcesImageTagMode(t *testing.T) {
	dep := &stubStageDeployer{}
	b := &Builder{deployer: dep}
	rep := &fakeReporter{}
	job := pipeline.Job{ID: "tag", Name: "SSH 部署TAG镜像", Type: "deploy_ssh_tag_image", Config: map[string]any{
		"serverId": "server", "artifactType": "archive", "containerName": "app",
	}}
	if err := b.runDeployJob(context.Background(), rep, job, "run", nil); err != nil {
		t.Fatal(err)
	}
	if dep.gotCfg["artifactType"] != "image" || dep.gotCfg[deploy.ImageTagModeKey] != "true" {
		t.Fatalf("tag image mode not injected: %+v", dep.gotCfg)
	}
	if dep.gotCfg["containerName"] != "app" {
		t.Fatalf("container name lost: %+v", dep.gotCfg)
	}
}

func TestIsTagImageDeployJobAlias(t *testing.T) {
	if !isTagImageDeployJob("deploy_ssh_tag_image") || !isTagImageDeployJob("deploy_ssh_tag") || isTagImageDeployJob("deploy_ssh") {
		t.Fatal("tag image job classifier mismatch")
	}
}
