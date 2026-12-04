package step10_test

import (
	"os"
	"path/filepath"
	"testing"
)

// Close is what lets the harvest read the checkout: it succeeds only once Podman's own "container exists" answers
// absent, or once it removed a container whose fresh inspection carries this run's faro.run and a faro.instance.
// A container still present whose ownership nothing confirms is kept, and the close fails.
func TestCloseFailsUnlessTheContainerIsConfirmedGoneOrOwned(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		inspected := func(edit func(l *listing)) func(t *testing.T, f runFixture) {
			return func(t *testing.T, f runFixture) {
				entry := containerListing(f.job.StageRunID, instanceID)
				edit(&entry)
				writeJSON(t, filepath.Join(f.fake.root, "inspection"), []containerInspection{inspectListing(entry)})
			}
		}
		for _, tc := range []struct {
			name    string
			present bool
			setup   func(t *testing.T, f runFixture)
			// confirmed is true when Close must succeed: removed when present, untouched when absent.
			confirmed bool
		}{
			{"absent", false, func(*testing.T, runFixture) {}, true},
			{"owned by this run", true, inspected(func(*listing) {}), true},
			{"without labels", true, inspected(func(l *listing) { l.Labels = nil }), false},
			{"without an instance label", true, inspected(func(l *listing) { delete(l.Labels, "faro.instance") }), false},
			{"labelled for another run", true, inspected(func(l *listing) {
				l.Labels["faro.run"] = "0193a1b2-c3d4-7e5f-8a9b-000000000009"
			}), false},
			// Only "container exists" exit 1 means absent: an inspect's exit 1 confirms nothing while exists finds it.
			{"inspect exit 1 while exists finds it", true, func(t *testing.T, f runFixture) {
				inspected(func(*listing) {})(t, f)
				f.fake.put(t, "inspect-absent", "")
			}, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := preparedRun(t)
				if tc.present {
					f.fake.put(t, "running", runName(f.job.StageRunID))
				}
				tc.setup(t, f)
				err := containerRuntime(f).Close(withTimeout(t), f.job)
				removed := sawPodmanVerb(f.fake.calls(t), "rm")
				switch {
				case tc.confirmed && err != nil:
					t.Fatalf("close of a container %s = %v, want nil", tc.name, err)
				case tc.confirmed && removed != tc.present:
					t.Errorf("close of a container %s removed one: %v, want %v", tc.name, removed, tc.present)
				case !tc.confirmed && err == nil:
					t.Errorf("close of a container %s returned nil: nothing confirms it gone", tc.name)
				case !tc.confirmed && removed:
					t.Errorf("close removed a container %s, whose ownership nothing confirms", tc.name)
				}
				if _, statErr := os.Stat(filepath.Join(f.fake.root, "running")); tc.present && !tc.confirmed && statErr != nil {
					t.Errorf("the container %s is gone: %v", tc.name, statErr)
				}
			})
		}
	})
}
