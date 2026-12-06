package queue

import (
	"cmp"
	"errors"
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/ops"
)

const (
	canonicalUTCLayout = "2006-01-02T15:04:05.000000000Z"
	nanosPerSecond     = 1_000_000_000
)

type parsedSwitch struct {
	sw         ops.Switch
	createdAt  time.Time
	expiresAt  *time.Time
	superseded *time.Time
}

type timeInterval struct {
	start time.Time
	end   time.Time
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

func isValidUTCTimestamp(s string) bool {
	if len(s) < 20 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' || s[len(s)-1] != 'Z' {
		return false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18} {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	if s[0] == '0' && s[1] == '0' && s[2] == '0' && s[3] == '0' {
		return false
	}
	fracEnd := len(s) - 1
	if fracEnd > 19 {
		fracLen := fracEnd - 20
		if s[19] != '.' || fracLen < 1 || fracLen > 9 {
			return false
		}
		for i := 20; i < fracEnd; i++ {
			if !isASCIIDigit(s[i]) {
				return false
			}
		}
	}
	return true
}

func parseUTC(ts contract.Timestamp) (time.Time, error) {
	s := string(ts)
	if !isValidUTCTimestamp(s) {
		return time.Time{}, errors.New("queue: invalid UTC timestamp " + s)
	}
	t, err := time.ParseInLocation(time.RFC3339Nano, s, time.UTC)
	if err != nil {
		return time.Time{}, errors.New("queue: invalid timestamp " + s)
	}
	if t.Year() < 1 || t.Year() > 9999 {
		return time.Time{}, errors.New("queue: timestamp out of contract range " + s)
	}
	return t, nil
}

func formatUTC(t time.Time) contract.Timestamp {
	return contract.Timestamp(t.UTC().Format(canonicalUTCLayout))
}

// elapsedParts returns non-negative (seconds, nanoseconds) between start and end without time.Duration overflow.
func elapsedParts(start, end time.Time) (int64, int64) {
	if !end.After(start) {
		return 0, 0
	}
	secs := end.Unix() - start.Unix()
	ns := int64(end.Nanosecond()) - int64(start.Nanosecond())
	if ns < 0 {
		secs--
		ns += nanosPerSecond
	}
	return secs, ns
}

func wholeSeconds(start, end time.Time) int {
	secs, _ := elapsedParts(start, end)
	return int(secs)
}

// pausedOverlapSeconds computes the whole-second overlap of [winStart, winEnd] with active pause intervals (level 1 or 2).
func pausedOverlapSeconds(switches []parsedSwitch, winStart, winEnd time.Time) int {
	if !winEnd.After(winStart) {
		return 0
	}
	var intervals []timeInterval
	for _, ps := range switches {
		if ps.sw.Kind != contract.SwitchKindPause || ps.sw.Value == nil || *ps.sw.Value == 0 {
			continue
		}
		start := ps.createdAt
		if start.Before(winStart) {
			start = winStart
		}
		end := winEnd
		if ps.superseded != nil && ps.superseded.Before(end) {
			end = *ps.superseded
		}
		if end.After(start) {
			intervals = append(intervals, timeInterval{start: start, end: end})
		}
	}
	if len(intervals) == 0 {
		return 0
	}
	slices.SortFunc(intervals, func(a, b timeInterval) int {
		if c := cmpTime(a.start, b.start); c != 0 {
			return c
		}
		return cmpTime(a.end, b.end)
	})
	var totalSecs, totalNS int64
	cur := intervals[0]
	for _, iv := range intervals[1:] {
		if !iv.start.After(cur.end) {
			if iv.end.After(cur.end) {
				cur.end = iv.end
			}
			continue
		}
		s, ns := elapsedParts(cur.start, cur.end)
		totalSecs += s
		totalNS += ns
		if totalNS >= nanosPerSecond {
			totalSecs += totalNS / nanosPerSecond
			totalNS %= nanosPerSecond
		}
		cur = iv
	}
	s, ns := elapsedParts(cur.start, cur.end)
	totalSecs += s
	totalNS += ns
	totalSecs += totalNS / nanosPerSecond
	return int(totalSecs)
}

func cmpTime(a, b time.Time) int {
	if a.Before(b) {
		return -1
	}
	if a.After(b) {
		return 1
	}
	return 0
}

func claimWaitSplit(switches []parsedSwitch, enqueuedAt, now time.Time) (int, contract.WaitSplit) {
	totalS := wholeSeconds(enqueuedAt, now)
	pausedS := min(pausedOverlapSeconds(switches, enqueuedAt, now), totalS)
	return totalS, contract.WaitSplit{
		PausedS:       pausedS,
		RetryBackoffS: 0,
		ContentionS:   totalS - pausedS,
	}
}

func admitWaitSplit(createdAt time.Time, retryAfter *time.Time, now time.Time) (int, contract.WaitSplit) {
	totalS := wholeSeconds(createdAt, now)
	backoffS := 0
	if retryAfter != nil && retryAfter.After(createdAt) {
		end := *retryAfter
		if end.After(now) {
			end = now
		}
		backoffS = min(wholeSeconds(createdAt, end), totalS)
	}
	return totalS, contract.WaitSplit{
		PausedS:       0,
		RetryBackoffS: backoffS,
		ContentionS:   totalS - backoffS,
	}
}

// EffectivePriority is the class a queued task competes in after aging.
func EffectivePriority(
	base contract.PriorityClass,
	enqueuedAt, now contract.Timestamp,
	agingS int,
) (contract.PriorityClass, error) {
	if !validPriorityClass(base) {
		return "", errors.New("queue: unknown priority class " + string(base))
	}
	from, err := parseUTC(enqueuedAt)
	if err != nil {
		return "", err
	}
	to, err := parseUTC(now)
	if err != nil {
		return "", err
	}
	switch effectivePriorityRank(base, from, to, agingS) {
	case 1:
		return contract.PriorityClassP1, nil
	case 2:
		return contract.PriorityClassP2, nil
	default:
		return contract.PriorityClassP3, nil
	}
}

func effectivePriorityRank(base contract.PriorityClass, enqueuedAt, now time.Time, agingS int) int {
	switch base {
	case contract.PriorityClassP1:
		return 1
	case contract.PriorityClassP2:
		return 2
	case contract.PriorityClassP3:
		secs, _ := elapsedParts(enqueuedAt, now)
		if secs >= int64(agingS) {
			return 2
		}
		return 3
	default:
		return cmp.Or(4)
	}
}
