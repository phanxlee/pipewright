package build

// image_check.go 实现「检查镜像」节点:不依赖本 run 的构建产物,按节点配置的
// registry / imageName / tag 到镜像仓库查询 manifest,确认外部 CI 已推送的镜像存在,
// 再登记为本次运行的 image 产物(含 digest 固定引用)供后续部署消费。

import (
	"context"
	"errors"
	"path"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/huangchengsir/pipewright/internal/dagrun"
	"github.com/huangchengsir/pipewright/internal/pipeline"
	"github.com/huangchengsir/pipewright/internal/project"
	"github.com/huangchengsir/pipewright/internal/run"
	"github.com/huangchengsir/pipewright/internal/vault"
)

// registryCheckedKey 标记该 image 产物来自仓库存在性检查(而非本地构建/推送),
// 恢复路径据此跳过本地 Docker 身份核对。
const registryCheckedKey = "registryChecked"

func isCheckImageJob(jobType string) bool {
	return strings.TrimSpace(jobType) == "check_image"
}

// runCheckImageJob 解析镜像引用 → 查询仓库 manifest → 登记 image 产物。
// 查询失败(不存在/无权限/网络/非法配置)返回 ErrBuildFailed,由阶段阻断下游部署。
func (b *Builder) runCheckImageJob(ctx context.Context, r *run.Run, stage pipeline.Stage, job pipeline.Job, rep dagrun.StageReporter, proj *project.Project, settings *pipeline.Settings) error {
	if ctx.Err() != nil {
		return run.ErrCanceled
	}
	commit := strings.TrimSpace(r.Trigger.Commit)
	if len(commit) > 7 {
		commit = commit[:7]
	}
	triggerTag, terr := b.triggerTagForImage(ctx, r, proj, job.Config)
	if terr != nil {
		_ = rep.Log(ctx, streamStderr, "check_image failed: latest tag unavailable")
		return ErrBuildFailed
	}
	target, err := resolveImagePushTargetWithTag(job.Config, b.resolveRegistry(settings, r.Trigger.ResolvedEnvironment), proj, commit, triggerTag, r.CreatedAt)
	if err != nil {
		_ = rep.Log(ctx, streamStderr, "check_image invalid configuration")
		return ErrBuildFailed
	}

	user, password := "", ""
	if target.credentialID != "" {
		if b.vault == nil {
			_ = rep.Log(ctx, streamStderr, "check_image registry credential unavailable")
			return ErrBuildFailed
		}
		plain, err := vault.Use(ctx, b.vault, target.credentialID)
		if err != nil || plain == "" {
			_ = rep.Log(ctx, streamStderr, "check_image registry credential unavailable")
			return ErrBuildFailed
		}
		user, password, _ = strings.Cut(plain, ":")
		if user == "" || password == "" || strings.IndexFunc(user, unicode.IsSpace) >= 0 || strings.IndexFunc(user, unicode.IsControl) >= 0 || strings.HasPrefix(user, "-") || strings.IndexFunc(password, unicode.IsControl) >= 0 {
			_ = rep.Log(ctx, streamStderr, "check_image registry credential requires username and password")
			return ErrBuildFailed
		}
	}

	run.RecordExecution(rep, run.ExecutionReal)
	scheme := target.scheme
	if scheme == "" {
		scheme = "https"
	}
	resolved, err := resolveReleaseRegistryImage(ctx, scheme+"://"+target.reference, user, password)
	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return run.ErrCanceled
	}
	if err != nil {
		_ = rep.Log(ctx, streamStderr, "check_image failed: image not found or registry check failed")
		return ErrBuildFailed
	}
	digest := ""
	if i := strings.LastIndex(resolved, "@"); i >= 0 {
		digest = resolved[i+1:]
	}
	if !imageManifestDigest.MatchString(digest) {
		_ = rep.Log(ctx, streamStderr, "check_image failed: image digest unavailable")
		return ErrBuildFailed
	}

	repository := imageReferenceRepository(target.reference)
	name := path.Base(repository)
	if name == "." || name == "/" || name == "" {
		if proj != nil {
			name = slugify(proj.Name)
		} else {
			name = ""
		}
	}
	if name == "" {
		name = "app"
	}
	art := run.Artifact{
		ID:        uuid.NewString(),
		Type:      run.ArtifactImage,
		Name:      name,
		Reference: target.reference,
		Metadata: map[string]any{
			"sourceStage":      stage.Name,
			"sourceStageId":    stage.ID,
			"sourceJob":        job.Name,
			"sourceJobId":      job.ID,
			"declarationIndex": 0,
			"pushed":           true,
			registryCheckedKey: true,
			"digestRepository": repository,
			"digest":           digest,
			"tag":              target.tag,
			"imageName":        target.imageName,
		},
	}
	if err := rep.EmitArtifact(ctx, art); err != nil {
		_ = rep.Log(ctx, streamStderr, "check_image artifact registration failed")
		return ErrBuildFailed
	}
	_ = rep.Log(ctx, streamStdout, "image exists: "+target.reference+"@"+digest)
	return nil
}
