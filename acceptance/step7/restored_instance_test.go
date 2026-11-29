package step7_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

func TestRestoredBrokerAfterCursorRebindAndFaroRestart(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.start()
		stream := b.next(events)
		cmd := b.prepare("lease-outlives-cursor-rebind")
		done := b.handle(cmd)
		post := b.next(submit)
		b.checkSubmit(post, cmd, old, secret)
		post.json(t, http.StatusCreated, "lease", b.view(cmd, 50, old, "granted", 6))
		b.finished(done, "granted")
		b.reportStarted(cmd)
		b.poll(50).json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "granted", 7))
		b.waitFor("original instance projection", func() bool { return b.projection(cmd) == "granted/7" })

		// The restored DB retained the saved event but rolled the lease back.
		// The subscriber hears from it before the watcher sees the older lease.
		stream.stream(t, info(21))
		b.waitFor("original cursor", func() bool { return b.cursor() == "0/21" })
		restored := id(21)
		b.health["instance_id"], b.status["instance_id"] = restored, restored
		stream = b.next(events)
		equal(t, stream.req.URL.Query().Get("since"), "21")
		equal(t, stream.req.URL.Query().Get("instance"), instance)
		frame := info(22)
		frame["instance_id"] = restored
		stream.stream(t, frame)
		b.waitFor("restored instance cursor", func() bool { return b.cursor() == "0/22" })
		equal(t, b.projection(cmd), "granted/7")
		equal(t, b.state(cmd), "running/-")
		equal(t, b.resetAlerts(), 0)
		b.stop()

		b.start()
		stream = b.next(events)
		equal(t, stream.req.URL.Query().Get("since"), "22")
		equal(t, stream.req.URL.Query().Get("instance"), restored)
		poll := b.poll(50)
		equal(t, poll.req.URL.Query().Get("since_rev"), "7")
		poll.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "expired", 3))
		b.pump()
		if b.historyGen() == 0 {
			time.Sleep(time.Second)
			b.pump()
		}
		if b.historyGen() == 0 {
			t.Fatalf("lower revision from restored broker left run %s with projection %s", b.state(cmd), b.projection(cmd))
		}
		equal(t, b.cursor(), "1/0")
		equal(t, b.projection(cmd), "unknown/7")
		equal(t, b.lostRuns(), 1)
		equal(t, b.resetAlerts(), 1)
		b.waitFor("fresh session after restore", func() bool { return b.sessions(t).Current.ID == fresh })
		b.finishLostRuns([]contract.CommandRecord{cmd})
	})
}
