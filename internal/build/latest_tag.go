package build

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/huangchengsir/pipewright/internal/gitauth"
	"github.com/huangchengsir/pipewright/internal/project"
	"github.com/huangchengsir/pipewright/internal/run"
	"github.com/huangchengsir/pipewright/internal/vault"
)

// triggerTagForImage resolves the trigger tag value for image tag templates.
// An explicit trigger/webhook tag wins; otherwise ${TAG} lazily resolves the
// repository's last tag so branch/scheduled/manual runs do not fail on empty tag.
func (b *Builder) triggerTagForImage(ctx context.Context, r *run.Run, proj *project.Project, cfg map[string]any) (string, error) {
	if r != nil {
		if tag := strings.TrimSpace(r.Trigger.Tag); tag != "" {
			return tag, nil
		}
	}
	template, err := imageConfigString(cfg, "tag")
	if err != nil || !strings.Contains(template, "${TAG}") {
		return "", nil
	}
	return b.resolveLatestTag(ctx, proj)
}

func (b *Builder) resolveLatestTag(ctx context.Context, proj *project.Project) (string, error) {
	if proj == nil || strings.TrimSpace(proj.RepoURL) == "" {
		return "", errors.New("image latest tag unavailable")
	}
	username, token := "", ""
	auth, release, authErr := vault.AcquireGitAuth(ctx, b.vault, proj.CredentialID)
	if authErr == nil {
		username, token = auth.Username, auth.Token
	} else {
		auth, release, authErr = vault.AcquireGitAuth(ctx, b.vault, "")
		if authErr == nil {
			username, token = auth.Username, auth.Token
		}
	}
	if release != nil {
		defer release()
	}
	gitCtx := gitauth.WithInsecureSkipTLS(ctx, proj.InsecureSkipTLS)
	if b.latestTag != nil {
		tag, err := b.latestTag(gitCtx, proj.RepoURL, username, token)
		if err != nil || strings.TrimSpace(tag) == "" {
			return "", errors.New("image latest tag unavailable")
		}
		return strings.TrimSpace(tag), nil
	}
	return latestRepoTag(gitCtx, proj.RepoURL, username, token)
}

func latestRepoTag(ctx context.Context, repoURL, username, token string) (string, error) {
	bad := errors.New("image latest tag unavailable")
	networkURL, err := gitauth.ResolveRepoURL(repoURL)
	if err != nil {
		return "", bad
	}
	auth, err := gitauth.AuthMethod(repoURL, username, token)
	if err != nil {
		return "", bad
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	remote := gogit.NewRemote(memory.NewStorage(), &config.RemoteConfig{Name: "origin", URLs: []string{networkURL}})
	refs, err := remote.ListContext(ctx, &gogit.ListOptions{Auth: auth, InsecureSkipTLS: gitauth.InsecureSkipTLS(ctx)})
	if err != nil {
		return "", bad
	}
	tags := make([]string, 0, len(refs))
	for _, ref := range refs {
		name := ref.Name()
		if name.IsTag() && !strings.HasSuffix(string(name), "^{}") {
			if short := strings.TrimSpace(name.Short()); short != "" {
				tags = append(tags, short)
			}
		}
	}
	if len(tags) == 0 {
		return "", bad
	}
	sort.Strings(tags)
	return tags[len(tags)-1], nil
}
