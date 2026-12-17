package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/basecamp/banyan/internal/queue"
)

// A heldRead is what one record read of a pull request queued at the window's start: its head, its
// checks and what it waited on, if anything.
type heldRead struct {
	at     int
	head   queue.SHA
	checks queue.Verdict
	wait   string
}

func readyAt(at int) heldRead { return heldRead{at, "a", queue.Success, ""} }

func waitingAt(at int, wait string) heldRead { return heldRead{at, "a", queue.Success, wait} }

// heldDay records each read in turn. With a push, the record at that minute pushes a candidate
// of the head it reads, which lands at land, and the trunk is read there a minute later.
func heldDay(reads []heldRead, push, land int) []queue.Recording {
	var recs []queue.Recording
	var b queue.Build
	for _, r := range reads {
		rec := replayTick(r.at, queue.PR{Number: 1, Head: r.head, Queued: replayStart, Checks: r.checks, Wait: r.wait})
		switch r.at {
		case push:
			b = queue.Build{SHA: "c", Base: "t", Pushed: rec.World.Now, Chain: []queue.Member{{Number: 1, Head: r.head, Merge: "c"}}}
			rec.Actions = []queue.Action{{Do: "push", Build: b}}
		case land:
			b.Verdict = queue.Success
			rec.World.Builds = []queue.Build{b}
			rec.Actions = []queue.Action{{Do: "land", SHA: b.SHA, Members: b.Chain}}
		}
		recs = append(recs, rec)
	}
	if land > 0 {
		next := replayTick(land + 1)
		next.World.Trunk = b.SHA
		recs = append(recs, next)
	}
	return recs
}

// rowFields is the row as its JSON gives it.
func rowFields(t *testing.T, recs []queue.Recording) map[string]any {
	t.Helper()
	data, err := json.Marshal(windowRow(t, recs, replayStart, replayStart.Add(2*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	json.Unmarshal(data, &fields)
	return fields
}

func wantFields(t *testing.T, fields map[string]any, want map[string]float64) {
	t.Helper()
	for key, value := range want {
		if got, ok := fields[key].(float64); !ok || got != value {
			t.Errorf("%s = %v, want %v", key, fields[key], value)
		}
	}
}

func TestPausedClocksAHoldLiftedBeforeATakeOutComesOffIt(t *testing.T) {
	recs := heldDay([]heldRead{readyAt(0), waitingAt(5, "it is labelled hold"), waitingAt(12, "it is labelled hold"), readyAt(20), readyAt(40)}, -1, -1)
	recs[4].Actions = []queue.Action{{Do: "eject", PR: 1, Cause: "culprit"}}
	wantFields(t, rowFields(t, recs), map[string]float64{
		"ejected_p90_minutes": 25, "ejected_p90_unpaused_minutes": 40,
		"paused_pull_requests": 1, "paused_minutes": 15,
	})
}

func TestPausedClocksReviewThreadsResolvedBeforeLandingComeOffEveryClock(t *testing.T) {
	for _, wait := range []string{"2 review threads are unresolved", "it has more review threads than the queue reads"} {
		t.Run(wait, func(t *testing.T) {
			// No record reads the pull request between 5 and 45: the gap is under the wait the
			// record at 5 read, and comes off as a whole.
			fields := rowFields(t, heldDay([]heldRead{readyAt(0), waitingAt(5, wait), readyAt(45), readyAt(60)}, 45, 60))
			wantFields(t, fields, map[string]float64{
				"wait_p50_minutes": 20, "wait_p50_unpaused_minutes": 60,
				"labelled_p50_minutes": 20, "labelled_p50_unpaused_minutes": 60,
				"queue_added_p50_minutes": 5, "queue_added_p50_unpaused_minutes": 45,
				"queue_added_p90_minutes": 5, "queue_added_p90_unpaused_minutes": 45,
				"queue_added_p95_minutes": 5, "queue_added_p95_unpaused_minutes": 45,
				"queue_added_over_30": 0, "queue_added_over_30_unpaused": 1,
				"queue_added_over_30_sum_minutes": 0, "queue_added_over_30_sum_unpaused_minutes": 45,
				"first_candidate_p90_minutes": 5, "first_candidate_over_30": 0,
				"held_first_waited": 0, "held_first_failed": 0, "held_first_dropped": 0, "held_first_passed": 0, "held_first_overtaken": 0, "held_first_other": 0,
				"split_ready_to_landed_p50_minutes": 20, "split_ready_to_landed_p90_minutes": 20,
				"split_ready_to_landed_p50_unpaused_minutes": 60, "split_ready_to_landed_p90_unpaused_minutes": 60,
				"paused_pull_requests": 1, "paused_minutes": 40,
			})
		})
	}
}

func TestPausedClocksNoOtherWaitStopsThem(t *testing.T) {
	for _, r := range []heldRead{
		waitingAt(5, "a review requests changes"),
		waitingAt(5, "it is a draft"),
		waitingAt(5, "its base is next, not main"),
		waitingAt(5, "its title or description lacks a summary; reword it"),
		{5, "a", queue.Failure, ""},
		{5, "a", queue.Pending, ""},
	} {
		t.Run(fmt.Sprint(r.wait, r.checks), func(t *testing.T) {
			fields := rowFields(t, heldDay([]heldRead{readyAt(0), r, readyAt(20), readyAt(40)}, 20, 40))
			wantFields(t, fields, map[string]float64{
				"wait_p50_minutes": 40, "wait_p50_unpaused_minutes": 40, "labelled_p50_minutes": 40,
				"queue_added_p50_minutes": 20, "paused_pull_requests": 0, "paused_minutes": 0,
			})
		})
	}
}

func TestPausedClocksAPauseBeforeReadyComesOffOnlyTheLabelledClock(t *testing.T) {
	fields := rowFields(t, heldDay([]heldRead{waitingAt(0, "it is labelled hold"), waitingAt(5, "1 review threads are unresolved"), readyAt(20), readyAt(40)}, 20, 40))
	wantFields(t, fields, map[string]float64{
		"wait_p50_minutes": 20, "wait_p50_unpaused_minutes": 20,
		"queue_added_p50_minutes": 0, "queue_added_p50_unpaused_minutes": 0,
		"labelled_p50_minutes": 20, "labelled_p50_unpaused_minutes": 40,
		"paused_pull_requests": 1, "paused_minutes": 20,
	})
}

func TestPausedClocksAHeadThatMovesUnderAHoldStartsItsOwnClock(t *testing.T) {
	hold := "it is labelled hold"
	fields := rowFields(t, heldDay([]heldRead{readyAt(0), waitingAt(5, hold), {15, "b", queue.Pending, hold}, {25, "b", queue.Success, hold}, {30, "b", queue.Success, ""}, {50, "b", queue.Success, ""}}, 30, 50))
	wantFields(t, fields, map[string]float64{
		"wait_p50_minutes": 20, "wait_p50_unpaused_minutes": 20,
		"labelled_p50_minutes": 25, "labelled_p50_unpaused_minutes": 50,
		"paused_pull_requests": 1, "paused_minutes": 25,
	})
}

func TestPausedClocksLeaveTheReplayComparedOnClocksThatRunThroughThem(t *testing.T) {
	recs := heldDay([]heldRead{readyAt(0), waitingAt(5, "it is labelled hold"), waitingAt(39, "2 review threads are unresolved"), readyAt(40), readyAt(72)}, 40, 72)
	out, err := captureLiveRun(t, writeLive(t, recs), shapes[0].Name, replayStart.Format(time.RFC3339), replayStart.Add(80*time.Minute).Format(time.RFC3339), true)
	if err != nil {
		t.Fatal(err)
	}
	var row struct {
		WaitP50Minutes *float64 `json:"wait_p50_minutes"`
		Simulated      struct {
			Landed         *float64 `json:"landed"`
			WaitP50Minutes *float64 `json:"wait_p50_minutes"`
		} `json:"simulated"`
		OverLive struct {
			WaitP50 *float64 `json:"wait_p50"`
			WaitP90 *float64 `json:"wait_p90"`
		} `json:"over_live"`
	}
	if err := json.Unmarshal([]byte(out), &row); err != nil {
		t.Fatal(err)
	}
	if row.Simulated.Landed == nil || *row.Simulated.Landed != 1 || *row.Simulated.WaitP50Minutes != 72 {
		t.Fatalf("the replay landed %v at %v minutes", row.Simulated.Landed, row.Simulated.WaitP50Minutes)
	}
	if row.OverLive.WaitP50 == nil || *row.OverLive.WaitP50 != 0 || row.OverLive.WaitP90 == nil || *row.OverLive.WaitP90 != 0 {
		t.Errorf("simulated over live: %v, %v, want 0 and 0", row.OverLive.WaitP50, row.OverLive.WaitP90)
	}
	if *row.WaitP50Minutes != 37 {
		t.Errorf("ready to landed %v, want 37", *row.WaitP50Minutes)
	}
}

func TestPausedClocksATakeOutWhollyUnderAHoldReadsZero(t *testing.T) {
	hold := "it is labelled hold"
	recs := heldDay([]heldRead{readyAt(0), waitingAt(0, hold), waitingAt(10, hold), readyAt(20)}, -1, -1)
	recs[3].Actions = []queue.Action{{Do: "eject", PR: 1, Cause: "culprit"}}
	wantFields(t, rowFields(t, recs), map[string]float64{"ejected_p90_minutes": 0, "ejected_p90_unpaused_minutes": 20, "paused_minutes": 20})
}

// A stretch is one record: when it reads, in seconds from the window's start, the pull requests it
// holds, its builds and its actions.
type stretch struct {
	at     time.Duration
	prs    []queue.PR
	builds []queue.Build
	acts   []queue.Action
}

func minute(m int) time.Duration { return time.Duration(m) * time.Minute }

func queuedPR(number int, head queue.SHA, queued time.Duration, wait string) queue.PR {
	return queue.PR{Number: number, Head: head, Queued: replayStart.Add(queued), Checks: queue.Success, Wait: wait}
}

func candidateOf(sha queue.SHA, pushed time.Duration, prs ...queue.PR) queue.Build {
	b := queue.Build{SHA: sha, Base: "t", Kind: queue.Candidate, Pushed: replayStart.Add(pushed)}
	for _, pr := range prs {
		b.Chain = append(b.Chain, queue.Member{Number: pr.Number, Head: pr.Head, Merge: sha})
	}
	return b
}

func pushOf(b queue.Build) []queue.Action { return []queue.Action{{Do: "push", Build: b}} }

func verdictOf(b queue.Build, v queue.Verdict) []queue.Build {
	b.Verdict = v
	return []queue.Build{b}
}

// landingOf is the record that lands b, and the one a minute later that reads the trunk there.
func landingOf(at time.Duration, b queue.Build, prs ...queue.PR) []stretch {
	return []stretch{{at, prs, verdictOf(b, queue.Success), []queue.Action{{Do: "land", SHA: b.SHA, Members: b.Chain}}}, {at: at + time.Minute}}
}

func stretched(reads ...[]stretch) []queue.Recording {
	var recs []queue.Recording
	for _, r := range slices.Concat(reads...) {
		rec := queue.Recording{World: queue.World{Now: replayStart.Add(r.at), Trunk: "t", PRs: r.prs, Builds: r.builds}, Actions: r.acts, Config: dials(1, 1, false)}
		if r.prs == nil && r.builds == nil && r.acts == nil && len(recs) > 0 && len(recs[len(recs)-1].Actions) > 0 {
			rec.World.Trunk = recs[len(recs)-1].Actions[0].SHA
		}
		recs = append(recs, rec)
	}
	return recs
}

func TestPausedClocksAFirstCandidateTakesThePausesBeforeIt(t *testing.T) {
	hold, ready := queuedPR(1, "a", 0, queue.HeldWait("hold")), queuedPR(1, "a", 0, "")
	first, second := candidateOf("c1", minute(40), ready), candidateOf("c2", minute(60), ready)
	recs := stretched([]stretch{
		{at: 0, prs: []queue.PR{ready}},
		{at: minute(5), prs: []queue.PR{hold}},
		{at: minute(25), prs: []queue.PR{ready}},
		{at: minute(40), prs: []queue.PR{ready}, acts: pushOf(first)},
		{at: minute(50), prs: []queue.PR{hold}, builds: verdictOf(first, queue.Failure)},
		{at: minute(55), prs: []queue.PR{ready}},
		{at: minute(60), prs: []queue.PR{ready}, acts: pushOf(second)},
	}, landingOf(minute(70), second, ready))
	wantFields(t, rowFields(t, recs), map[string]float64{
		"queue_added_p50_minutes": 35, "queue_added_over_30": 1, "queue_added_over_30_unpaused": 1,
		"first_candidate_p90_minutes": 20, "first_candidate_over_30": 0,
		"held_first_waited": 0, "held_first_failed": 1, "held_first_dropped": 0, "held_first_passed": 0, "held_first_overtaken": 0, "held_first_other": 0,
	})
}

func TestPausedClocksComeOffAsDurationsNotRoundedMinutes(t *testing.T) {
	hold, ready := queuedPR(1, "a", 0, queue.HeldWait("hold")), queuedPR(1, "a", 0, "")
	b := candidateOf("c", minute(32)+4*time.Second, ready)
	recs := stretched([]stretch{
		{at: 0, prs: []queue.PR{ready}},
		{at: minute(5), prs: []queue.PR{hold}},
		{at: minute(7) + 4*time.Second, prs: []queue.PR{ready}},
		{at: minute(32) + 4*time.Second, prs: []queue.PR{ready}, acts: pushOf(b)},
	}, landingOf(minute(42)+4*time.Second, b, ready))
	wantFields(t, rowFields(t, recs), map[string]float64{"queue_added_p50_minutes": 30, "queue_added_over_30": 0, "queue_added_over_30_unpaused": 1})
}

func TestPausedClocksStopAtALeaveAndAReturnToTheQueue(t *testing.T) {
	t.Run("held, then back with a new queued time", func(t *testing.T) {
		back := queuedPR(1, "a", minute(15), "")
		b := candidateOf("c", minute(25), back)
		recs := stretched([]stretch{
			{at: 0, prs: []queue.PR{queuedPR(1, "a", 0, "")}},
			{at: minute(5), prs: []queue.PR{queuedPR(1, "a", 0, queue.HeldWait("hold"))}},
			{at: minute(25), prs: []queue.PR{back}, acts: pushOf(b)},
		}, landingOf(minute(35), b, back))
		wantFields(t, rowFields(t, recs), map[string]float64{
			"wait_p50_minutes": 20, "wait_p50_unpaused_minutes": 20,
			"labelled_p50_minutes": 35, "labelled_p50_unpaused_minutes": 35,
			"paused_pull_requests": 0, "paused_minutes": 0,
		})
	})
	t.Run("held, then an hour later back", func(t *testing.T) {
		back := queuedPR(1, "a", minute(60), "")
		b := candidateOf("c", minute(65), back)
		recs := stretched([]stretch{
			{at: 0, prs: []queue.PR{queuedPR(1, "a", 0, queue.HeldWait("hold"))}},
			{at: minute(65), prs: []queue.PR{back}, acts: pushOf(b)},
		}, landingOf(minute(75), b, back))
		wantFields(t, rowFields(t, recs), map[string]float64{
			"wait_p50_minutes": 15, "labelled_p50_minutes": 75, "labelled_p50_unpaused_minutes": 75,
			"paused_pull_requests": 0, "paused_minutes": 0,
		})
	})
}

func TestPausedClocksRunOnBesideATickThatCouldNotReadTheQueuedTime(t *testing.T) {
	// The tick at 25 writes its own time where it could not read the queued time: the stretches
	// either side of it run, and the hold stops the clocks on the others.
	hold, ready := queuedPR(1, "a", 0, queue.HeldWait("hold")), queuedPR(1, "a", 0, "")
	b := candidateOf("c", minute(45), ready)
	recs := stretched([]stretch{
		{at: 0, prs: []queue.PR{ready}},
		{at: minute(5), prs: []queue.PR{hold}},
		{at: minute(15), prs: []queue.PR{hold}},
		{at: minute(25), prs: []queue.PR{queuedPR(1, "a", minute(25), queue.HeldWait("hold"))}},
		{at: minute(35), prs: []queue.PR{hold}},
		{at: minute(45), prs: []queue.PR{ready}, acts: pushOf(b)},
	}, landingOf(minute(55), b, ready))
	wantFields(t, rowFields(t, recs), map[string]float64{
		"labelled_p50_minutes": 35, "labelled_p50_unpaused_minutes": 55,
		"wait_p50_minutes": 35, "wait_p50_unpaused_minutes": 55,
		"queue_added_p50_minutes": 25, "queue_added_p50_unpaused_minutes": 45, "first_candidate_p90_minutes": 25,
		"split_ready_to_landed_p50_minutes": 35, "split_ready_to_landed_p50_unpaused_minutes": 55,
		"paused_pull_requests": 1, "paused_minutes": 20,
	})
}

func TestPausedClocksReadTheEnginesOwnWaits(t *testing.T) {
	for _, wait := range []string{queue.HeldWait("hold"), queue.ThreadsWait(1), queue.ThreadsWait(12), queue.MoreThreadsWait} {
		if !ownWait(wait) {
			t.Errorf("%q does not stop the clocks", wait)
		}
	}
	// As the records hold them: a change of the engine's wording must come here too.
	for wait, stops := range map[string]bool{
		"it is labelled hold": true, "1 review threads are unresolved": true, "12 review threads are unresolved": true, "it has more review threads than the queue reads": true,
		"it is labelled ": false, "no review threads are unresolved": false, "0 review threads are unresolved": false, " review threads are unresolved": false,
		"-1 review threads are unresolved": false, "+1 review threads are unresolved": false, "a review requests changes": false, "": false,
	} {
		if ownWait(wait) != stops {
			t.Errorf("%q stops the clocks: %v, want %v", wait, ownWait(wait), stops)
		}
	}
}

func TestPausedClocksCountAMinuteOnceThoughTwoPausesHoldIt(t *testing.T) {
	ready := queuedPR(1, "a", 0, "")
	b := candidateOf("c", minute(40), ready)
	recs := stretched([]stretch{
		{at: 0, prs: []queue.PR{ready}},
		{at: minute(5), prs: []queue.PR{queuedPR(1, "a", 0, queue.HeldWait("hold"))}},
		{at: minute(40), prs: []queue.PR{ready, ready}, acts: pushOf(b)},
	}, landingOf(minute(50), b, ready))
	wantFields(t, rowFields(t, recs), map[string]float64{
		"wait_p50_minutes": 15, "queue_added_p50_minutes": 5, "paused_pull_requests": 1, "paused_minutes": 35,
	})
}

func TestPausedClocksTakeOnlyTheirOwnHeadsPausesOffTheReadyClock(t *testing.T) {
	ready := queuedPR(1, "a", 0, "")
	b := candidateOf("c", minute(25), ready)
	recs := stretched([]stretch{
		{at: 0, prs: []queue.PR{ready}},
		{at: minute(5), prs: []queue.PR{queuedPR(1, "b", 0, queue.HeldWait("hold"))}},
		{at: minute(25), prs: []queue.PR{ready}, acts: pushOf(b)},
	}, landingOf(minute(40), b, ready))
	wantFields(t, rowFields(t, recs), map[string]float64{
		"wait_p50_minutes": 40, "labelled_p50_minutes": 20, "queue_added_p50_minutes": 25,
	})
}

func TestPausedClocksTakeNothingFromBeforeReadyOffTheQueueAdded(t *testing.T) {
	fields := rowFields(t, heldDay([]heldRead{waitingAt(0, queue.HeldWait("hold")), readyAt(20), readyAt(35), readyAt(50)}, 35, 50))
	wantFields(t, fields, map[string]float64{
		"queue_added_p50_minutes": 15, "wait_p50_minutes": 30,
		"labelled_p50_minutes": 30, "labelled_p50_unpaused_minutes": 50, "paused_minutes": 20,
	})
}

func TestPausedClocksTakeNothingFromAfterTheirEnd(t *testing.T) {
	t.Run("a hold after the push", func(t *testing.T) {
		fields := rowFields(t, heldDay([]heldRead{readyAt(0), readyAt(20), waitingAt(25, queue.HeldWait("hold")), readyAt(35), readyAt(50)}, 20, 50))
		wantFields(t, fields, map[string]float64{"wait_p50_minutes": 40, "queue_added_p50_minutes": 20})
	})
	t.Run("a hold across the push", func(t *testing.T) {
		ready := queuedPR(1, "a", 0, "")
		b := candidateOf("c", minute(20), ready)
		recs := stretched([]stretch{
			{at: 0, prs: []queue.PR{ready}},
			{at: minute(15), prs: []queue.PR{queuedPR(1, "a", 0, queue.HeldWait("hold"))}},
			{at: minute(25), prs: []queue.PR{ready}, builds: verdictOf(b, queue.Pending)},
		}, landingOf(minute(40), b, ready))
		wantFields(t, rowFields(t, recs), map[string]float64{"wait_p50_minutes": 30, "queue_added_p50_minutes": 15})
	})
}

func TestPausedClocksStopOnlyThePullRequestHeld(t *testing.T) {
	one, two := queuedPR(1, "a", 0, ""), queuedPR(2, "a", 0, "")
	b := candidateOf("c", minute(45), one, two)
	recs := stretched([]stretch{
		{at: 0, prs: []queue.PR{one, two}},
		{at: minute(5), prs: []queue.PR{queuedPR(1, "a", 0, queue.ThreadsWait(1)), two}},
		{at: minute(45), prs: []queue.PR{one, two}, acts: pushOf(b)},
	}, landingOf(minute(60), b, one, two))
	wantFields(t, rowFields(t, recs), map[string]float64{
		"queue_added_p50_minutes": 25, "queue_added_sum_minutes": 50, "queue_added_over_30": 1, "queue_added_over_30_sum_minutes": 45,
		"paused_pull_requests": 1, "paused_minutes": 40,
	})
}

func TestPausedClocksTakePausesFromTheRecordsBeforeTheWindow(t *testing.T) {
	ready := queuedPR(1, "a", -minute(30), "")
	b := candidateOf("c", minute(10), ready)
	recs := stretched([]stretch{
		{at: -minute(30), prs: []queue.PR{ready}},
		{at: -minute(20), prs: []queue.PR{queuedPR(1, "a", -minute(30), queue.HeldWait("hold"))}},
		{at: -minute(10), prs: []queue.PR{ready}},
		{at: minute(10), prs: []queue.PR{ready}, acts: pushOf(b)},
	}, landingOf(minute(20), b, ready))
	wantFields(t, rowFields(t, recs), map[string]float64{
		"wait_p50_minutes": 40, "wait_p50_unpaused_minutes": 50, "labelled_p50_minutes": 40,
		"queue_added_p50_minutes": 30, "paused_pull_requests": 1, "paused_minutes": 10,
	})
}

func TestPausedClocksLeaveTheReplayComparedOnClocksThatRunThroughThemUnbounded(t *testing.T) {
	recs := heldDay([]heldRead{readyAt(0), waitingAt(5, "it is labelled hold"), waitingAt(39, "2 review threads are unresolved"), readyAt(40), readyAt(72)}, 40, 72)
	out, err := captureLiveRun(t, writeLive(t, recs), shapes[0].Name, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	type waits struct {
		WaitP50 *float64 `json:"wait_p50"`
		WaitP90 *float64 `json:"wait_p90"`
	}
	var row struct {
		waits
		WaitP50Unpaused *float64 `json:"wait_p50_unpaused"`
		WaitP90Unpaused *float64 `json:"wait_p90_unpaused"`
		Simulated       waits    `json:"simulated"`
		OverLive        waits    `json:"over_live"`
	}
	if err := json.Unmarshal([]byte(out), &row); err != nil {
		t.Fatal(err)
	}
	if row.WaitP50 == nil || row.WaitP50Unpaused == nil || *row.WaitP50 == *row.WaitP50Unpaused {
		t.Fatalf("ready to landed %v builds, run through its pauses %v: want them apart", row.WaitP50, row.WaitP50Unpaused)
	}
	if want := fractionOver(row.Simulated.WaitP50, row.WaitP50Unpaused); want == nil || row.OverLive.WaitP50 == nil || *row.OverLive.WaitP50 != *want {
		t.Errorf("simulated over live at the median: %s, want %s", shown(row.OverLive.WaitP50), shown(want))
	}
	if want := fractionOver(row.Simulated.WaitP90, row.WaitP90Unpaused); want == nil || row.OverLive.WaitP90 == nil || *row.OverLive.WaitP90 != *want {
		t.Errorf("simulated over live at p90: %s, want %s", shown(row.OverLive.WaitP90), shown(want))
	}
}

func shown(x *float64) string {
	if x == nil {
		return "nothing"
	}
	return fmt.Sprint(*x)
}

func TestPausedClocksTakeEachPausedMinuteWithinAClockOnce(t *testing.T) {
	head := recordedHead{1, "a", replayStart}
	span := func(from, to int) pause {
		return pause{head, replayStart.Add(minute(from)), replayStart.Add(minute(to))}
	}
	for _, c := range []struct {
		name     string
		pauses   []pause
		from, to int
		off      int
	}{
		{"across the clock's start", []pause{span(0, 20)}, 10, 30, 10},
		{"across the clock's end", []pause{span(20, 40)}, 10, 30, 10},
		{"overlapping", []pause{span(5, 25), span(15, 35)}, 0, 60, 30},
		{"one inside another", []pause{span(5, 40), span(10, 20)}, 0, 60, 35},
		{"wholly before", []pause{span(0, 10)}, 10, 30, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if off := pausedWithin(c.pauses, &head, replayStart.Add(minute(c.from)), replayStart.Add(minute(c.to))); off != minute(c.off) {
				t.Errorf("%v off, want %v", off, minute(c.off))
			}
		})
	}
	t.Run("the head's queued time read in another zone", func(t *testing.T) {
		elsewhere := recordedHead{1, "a", replayStart.In(time.FixedZone("elsewhere", 3600))}
		if off := pausedWithin([]pause{span(5, 25)}, &elsewhere, replayStart, replayStart.Add(minute(60))); off != minute(20) {
			t.Errorf("%v off, want 20m", off)
		}
	})
}
