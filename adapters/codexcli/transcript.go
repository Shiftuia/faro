package codexcli

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// rolloutPrefix and rolloutExt frame a rollout's file name: rollout-<timestamp>-<thread>.jsonl.
const (
	rolloutPrefix = "rollout-"
	rolloutExt    = ".jsonl"
)

// validThread reports a thread id that can be an argument and the tail of a file name as it is:
// letters, digits and dashes.
func validThread(thread string) bool {
	if thread == "" || len(thread) > maxThreadBytes {
		return false
	}
	return !strings.ContainsFunc(thread, func(r rune) bool {
		letter, digit := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z', r >= '0' && r <= '9'
		return !letter && !digit && r != '-'
	})
}

// homeOf is the account's CODEX_HOME: the directory its login file is in.
func homeOf(tokenFile string) string { return filepath.Dir(tokenFile) }

// findRollout is the thread's own rollout under home's sessions, the newest day first, "" when
// there is none. A link is never followed: only a regular file in real year/month/day directories
// is one.
func findRollout(home, thread string) string {
	if !validThread(thread) {
		return ""
	}
	suffix := "-" + thread + rolloutExt
	dir := filepath.Join(home, sessionsDir)
	var walk func(dir string, depth int) string
	walk = func(dir string, depth int) string {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return ""
		}
		for i := len(entries) - 1; i >= 0; i-- {
			entry := entries[i]
			path := filepath.Join(dir, entry.Name())
			switch {
			case depth < 3 && entry.Type().IsDir():
				if found := walk(path, depth+1); found != "" {
					return found
				}
			case depth == 3 && entry.Type().IsRegular() &&
				strings.HasPrefix(entry.Name(), rolloutPrefix) && strings.HasSuffix(entry.Name(), suffix):
				return path
			}
		}
		return ""
	}
	return walk(dir, 0)
}

// Transcript reads the thread's rollout again as it is now, keeping the offsets of what the run
// appended. Only a rollout of session itself, a regular file in a real year/month/day directory
// under this job's account home, is ever opened; the rollout is never copied.
func (r *Runner) Transcript(job contract.Job, ref contract.TranscriptRef, session string) *contract.TranscriptRef {
	agent := job.Spec.Agent
	if agent == nil || !validThread(session) {
		return nil
	}
	home := homeOf(string(agent.TokenFile))
	path := string(ref.Path)
	rel, err := filepath.Rel(filepath.Join(home, sessionsDir), path)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	name := filepath.Base(rel)
	if len(strings.Split(rel, string(filepath.Separator))) != 4 ||
		!strings.HasPrefix(name, rolloutPrefix) || !strings.HasSuffix(name, "-"+session+rolloutExt) {
		return nil
	}
	now := worker.TranscriptRef(home, path, int64(ref.OffsetEnd))
	if now != nil {
		now.OffsetStart, now.OffsetEnd = ref.OffsetStart, ref.OffsetEnd
	}
	return now
}
