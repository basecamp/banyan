package main

import (
	"encoding/json"
	"fmt"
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
				"queue_added_over_30": 0, "queue_added_over_30_unpaused": 1,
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
