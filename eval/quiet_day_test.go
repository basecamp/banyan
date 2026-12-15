package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/basecamp/banyan/internal/queue"
)

// quietDay is the simulated half of a recorded day with no red candidate anywhere in its records.
const quietDay = `{"landed":1.93,"wait_p50":1.8333333333333333,"wait_p90":3.6666666666666665,"builds_per_landing":1.5129533678756477,"unblamed_red_candidates":0,"candidates_without_a_culprit":2,"culprits_unattributed":0,"unejected_guilty_heads":0,"red_trunk_spans":0,"unfixed_red_trunk_spans":0,"unplayed_red_trunk_spans":0,"unplayed_red_trunk_minutes":0,"departures_after_an_unconfirmed_plan":0,"invariant_failures":0,"excused_take_outs":0,"waiting_at_open":2,"opening_plan":{"actions":1,"missing":{"push":1},"extra":{"note":2,"push":1}},"next_plan":{"actions":0,"missing":{},"extra":{"push":1}},"settings_in_window":1,"acts":{"checks":0,"conflict":0,"ejected":0,"head":0,"hold":0,"label":0,"settings":0,"unlabel":0,"wait":0},"unattributed_holds":0,"wait_p50_minutes":22,"wait_p90_minutes":44,"whole_builds":2.92,"probes":0,"red_builds":0,"queue_added_p50_minutes":12,"queue_added_p90_minutes":32,"queue_added_over_30":0.23,"red_candidates":0,"red_pull_requests":0,"ejected_as_cause":0,"left_waiting":0.07,"landed_on_builds_standing_at_open":0}`

func TestReplayOfADayWithNoRedCandidateGivesItsPinnedRow(t *testing.T) {
	recs := durationBuild([]queue.Recording{replayTick(0, replayPR(1), replayPR(2))}, 10)
	second := queue.Build{SHA: "second", Pushed: replayStart.Add(20 * time.Minute), Verdict: queue.Success}
	errored := queue.Build{SHA: "errored", Kind: queue.Check, Pushed: replayStart.Add(22 * time.Minute), Verdict: queue.Error}
	recs = append(recs, recordAt(recs, 32, second), recordAt(recs, 34, errored), replayTick(60))
	was, w, _ := replayWindow(t, recs, 60)
	_, sim := w.simulate(Shape{}, was)
	row, _ := json.Marshal(sim)
	if string(row) != quietDay {
		t.Fatalf("row %s", row)
	}
}
