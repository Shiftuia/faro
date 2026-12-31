package podman

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// VerifyImages runs "podman image exists" for the ref and the check_ref of every configured image row, in key order,
// before the daemon ever serves intake (ADR 0026 extended): a missing image or a probe error
// refuses startup naming the row's key and ref. Faro never pulls or builds an image: Ansible
// provides every digest on the host, and a start job only ever carries a stage's own resolved,
// digest-pinned ref.
func VerifyImages(ctx context.Context, executable string, images map[string]contract.ImageRow) error {
	if executable == "" {
		executable = "podman"
	}
	for _, key := range slices.Sorted(maps.Keys(images)) {
		refs := []string{images[key].Ref}
		if check := images[key].CheckRef; check != nil {
			refs = append(refs, *check)
		}
		for _, ref := range refs {
			cmd := exec.CommandContext(ctx, executable, "image", "exists", ref)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("adapters/podman: image %s (%s): %w: %s", key, ref, err, strings.TrimSpace(stderr.String()))
			}
		}
	}
	return nil
}
