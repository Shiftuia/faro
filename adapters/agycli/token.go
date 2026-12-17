package agycli

import "github.com/Shiftuia/faro/worker"

// Secrets validates one account (ADR 0034): token_file is the account's HOME, checked by
// worker.CheckHomeAccount. No secret is ever handed over: the account is its home, which a turn
// names and a container mounts.
func (r *Runner) Secrets(path string) ([]worker.Secret, error) {
	return nil, worker.CheckHomeAccount(path)
}
