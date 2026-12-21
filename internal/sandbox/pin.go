package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// pinRepo is where afm keeps the tags that hold each stack's runner image.
// A stack names its image by afm's tag rather than by bare ID: rebuilding
// the runner's tag leaves the old image untagged, and Docker Desktop's
// containerd store then removes it even while containers run from it, after
// which compose reads sha256:<id> as an image to pull.
const pinRepo = "afm-pin/"

// pinRef is the tag afm holds on image id for a project.
func pinRef(project, id string) string {
	short := strings.TrimPrefix(id, "sha256:")
	if len(short) > 12 {
		short = short[:12]
	}
	return pinRepo + project + ":" + short
}

// imageIDOf is the ID image has now, or image itself when docker cannot
// name it, such as one still to be pulled.
func imageIDOf(ctx context.Context, d Docker, dir, image string) string {
	out, err := d.Run(ctx, dir, "image", "inspect", "--format", "{{.Id}}", image)
	id := strings.TrimSpace(out)
	if err != nil || id == "" || strings.ContainsAny(id, " \n") {
		return image
	}
	return id
}

// pinImage is what a project's stack names for image: afm's own tag on the
// image's ID now. An image docker cannot name keeps its
// tag; one docker cannot tag keeps its ID, as before.
func pinImage(ctx context.Context, d Docker, dir, project, image string) string {
	id := imageIDOf(ctx, d, dir, image)
	if id == image {
		return image
	}
	ref := pinRef(project, id)
	if _, err := d.Run(ctx, dir, "image", "tag", id, ref); err != nil {
		return id
	}
	return ref
}

// unpin removes the tags afm made for project, and no other: only tags in
// afm's own repository for that project are listed.
func unpin(ctx context.Context, d Docker, dir, project string) error {
	repo := pinRepo + project
	out, err := d.Run(ctx, dir, "image", "ls", "--format", "{{.Repository}}:{{.Tag}}", repo)
	if err != nil {
		return fmt.Errorf("list %s: %w", repo, err)
	}
	var errs []string
	for _, ref := range strings.Fields(out) {
		if !strings.HasPrefix(ref, repo+":") {
			continue
		}
		if _, err := d.Run(ctx, dir, "image", "rm", ref); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("remove %s: %s", repo, strings.Join(errs, "; "))
	}
	return nil
}

// repin pins a stack to its runner's image again when the image it names is
// gone from the host anyway, such as removed by hand or named by a bare ID
// by an older afm, so the check runs rather than failing to pull. It says
// what changed, or nothing when the stack is left as it was.
func repin(ctx context.Context, d Docker, st StackStatus) string {
	if st.RunnerImage == "" {
		return ""
	}
	cfg, err := readCompose(st.ComposeFile)
	if err != nil {
		return ""
	}
	services, _ := cfg["services"].(map[string]any)
	check, _ := services[checkService].(map[string]any)
	pinned, _ := check["image"].(string)
	if pinned == "" || pinned == st.RunnerImage || !gone(ctx, d, st.Dir, pinned) {
		return ""
	}
	now := pinImage(ctx, d, st.Dir, st.Project, st.RunnerImage)
	for _, name := range []string{nsService, checkService} {
		if svc, ok := services[name].(map[string]any); ok && svc["image"] == pinned {
			svc["image"] = now
		}
	}
	if err := saveCompose(st.ComposeFile, cfg); err != nil {
		return ""
	}
	return fmt.Sprintf("the check runner's image %s was gone from this machine, so the stack now runs %s, the image %s names now",
		pinned, now, st.RunnerImage)
}

// gone is whether docker says image is not on the host. Any other failure
// leaves the stack alone, as compose would then fail the same way.
func gone(ctx context.Context, d Docker, dir, image string) bool {
	_, err := d.Run(ctx, dir, "image", "inspect", "--format", "{{.Id}}", image)
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such image")
}

func readCompose(path string) (map[string]any, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: afm's own compose file
	if err != nil {
		return nil, fmt.Errorf("read the stack: %w", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("read the stack: %w", err)
	}
	return cfg, nil
}

// saveCompose writes afm's copy of a stack's config, which only afm reads.
func saveCompose(path string, cfg map[string]any) error {
	data, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("write the stack: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write the stack: %w", err)
	}
	return nil
}
