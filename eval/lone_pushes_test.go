package main

import (
	"testing"

	"github.com/basecamp/banyan/internal/queue"
)

func loneCandidate(sha queue.SHA, numbers ...int) queue.Build {
	b := queue.Build{SHA: sha, Pushed: replayStart}
	for _, n := range numbers {
		b.Chain = append(b.Chain, queue.Member{Number: n, Head: replayPR(n).Head, Merge: sha})
	}
	return b
}

// loneTicks pushes the builds in the first tick beside the unanswered ones, answers each ten
// minutes later with a pass unless it already holds a verdict, and lands the candidates that
// pass one tick at a time.
func loneTicks(unanswered []queue.Build, pushes ...queue.Build) []queue.Recording {
	prs := []queue.PR{replayPR(1), replayPR(2)}
	first := replayTick(0, prs...)
	first.World.Builds = unanswered
	answers := replayTick(10, prs...)
	var landing []queue.Build
	for _, b := range pushes {
		first.Actions = append(first.Actions, queue.Action{Do: "push", Build: b})
		if b.Verdict == queue.Pending {
			b.Verdict = queue.Success
		}
		answers.World.Builds = append(answers.World.Builds, b)
		if b.Verdict == queue.Success && b.Kind == queue.Candidate && len(b.Chain) > 0 {
			landing = append(landing, b)
		}
	}
	recs := []queue.Recording{first, answers}
	for i, b := range landing {
		rec := replayTick(11+i, prs...)
		if i > 0 {
			rec.World.Trunk = landing[i-1].SHA
		}
		rec.Actions = []queue.Action{{Do: "land", SHA: b.SHA, Members: b.Chain}}
		recs = append(recs, rec)
	}
	last := replayTick(11 + len(landing))
	if len(landing) > 0 {
		last.World.Trunk = landing[len(landing)-1].SHA
	}
	return durationBuild(append(recs, last), 5)
}

func loneRow(t *testing.T, unanswered []queue.Build, pushes ...queue.Build) liveRow {
	t.Helper()
	_, _, row := replayWindow(t, loneTicks(unanswered, pushes...), 30)
	return row
}

func TestLiveLeavesOutALonePushOntoAnIdleQueueWithItsLandings(t *testing.T) {
	failed := loneCandidate("a", 1)
	failed.Verdict = queue.Failure
	round, check, probe := loneCandidate("a", 1), loneCandidate("a", 1), loneCandidate("a", 1)
	round.Round = 1
	check.Kind, probe.Kind = queue.Check, queue.Probe
	probeFirst, checkFirst := loneCandidate("p", 1), loneCandidate("c", 1)
	probeFirst.Kind, checkFirst.Kind, checkFirst.Round = queue.Probe, queue.Check, 1
	for _, c := range []struct {
		name               string
		unanswered, pushes []queue.Build
		lone, landings     int
	}{
		{"alone onto an idle queue", nil, []queue.Build{loneCandidate("a", 1)}, 1, 1},
		{"while another build is unanswered", []queue.Build{{SHA: "out", Kind: queue.Probe, Pushed: replayStart}}, []queue.Build{loneCandidate("a", 1)}, 0, 0},
		{"beside an answered build", []queue.Build{{SHA: "done", Kind: queue.Probe, Pushed: replayStart, Verdict: queue.Success}}, []queue.Build{loneCandidate("a", 1)}, 1, 1},
		{"second in its tick", nil, []queue.Build{loneCandidate("a", 1), loneCandidate("b", 2)}, 1, 1},
		{"failed", nil, []queue.Build{failed}, 1, 0},
		{"failed, with a second candidate of its pull request landing from the same tick", nil, []queue.Build{failed, loneCandidate("b", 1)}, 1, 0},
		{"after a probe in its tick", nil, []queue.Build{probeFirst, loneCandidate("b", 2)}, 0, 0},
		{"after a check of a later round in its tick", nil, []queue.Build{checkFirst, loneCandidate("b", 2)}, 0, 0},
		{"of two pull requests", nil, []queue.Build{loneCandidate("a", 1, 2)}, 0, 0},
		{"a candidate of a blame round", nil, []queue.Build{round}, 0, 0},
		{"a check", nil, []queue.Build{check}, 0, 0},
		{"a probe", nil, []queue.Build{probe}, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if row := loneRow(t, c.unanswered, c.pushes...); row.LonePushesOntoAnIdleQueue != c.lone || row.LandingsOfLonePushes != c.landings {
				t.Fatalf("%d lone pushes with %d landings, want %d with %d", row.LonePushesOntoAnIdleQueue, row.LandingsOfLonePushes, c.lone, c.landings)
			}
		})
	}
}

func TestLiveGivesBuildsPerLandingWithAndWithoutLonePushes(t *testing.T) {
	row := loneRow(t, nil, loneCandidate("a", 1), loneCandidate("b", 2))
	if row.Landed != 2 || row.WholeBuilds != 3 || row.BuildsPerLanding == nil || *row.BuildsPerLanding != 1.5 || row.BuildsPerLandingWithoutLone == nil || *row.BuildsPerLandingWithoutLone != 2 {
		t.Fatalf("landed %d, whole builds %d, builds per landing %v, without the lone push %v", row.Landed, row.WholeBuilds, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutLone))
	}
	if row := loneRow(t, nil, loneCandidate("a", 1)); row.BuildsPerLandingWithoutLone != nil {
		t.Fatalf("every landing a lone push's, and builds per landing without them %v", *row.BuildsPerLandingWithoutLone)
	}
}

func TestLiveTakesALonePushOffTheBuildsItWasCountedIn(t *testing.T) {
	failed := loneCandidate("a", 1)
	failed.Verdict = queue.Failure
	row := loneRow(t, nil, failed, loneCandidate("b", 2))
	if row.Landed != 1 || row.LonePushesOntoAnIdleQueue != 1 || row.BuildsPerLanding == nil || *row.BuildsPerLanding != 3 || row.BuildsPerLandingWithoutLone == nil || *row.BuildsPerLandingWithoutLone != 2 {
		t.Fatalf("landed %d, %d lone pushes, builds per landing %v, without the lone push %v", row.Landed, row.LonePushesOntoAnIdleQueue, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutLone))
	}

	lead := replayTick(-5, replayPR(1), replayPR(2))
	early := loneCandidate("a", 1)
	early.Pushed = lead.World.Now
	lead.Actions = []queue.Action{{Do: "push", Build: early}}
	_, _, row = replayWindow(t, append([]queue.Recording{lead}, loneTicks(nil, loneCandidate("a", 1))...), 30)
	if row.Landed != 1 || row.LonePushesOntoAnIdleQueue != 0 || row.LandingsOfLonePushes != 0 || row.BuildsPerLanding == nil || row.BuildsPerLandingWithoutLone == nil || *row.BuildsPerLandingWithoutLone != *row.BuildsPerLanding {
		t.Fatalf("pushed first before the window: landed %d, %d lone pushes with %d landings, builds per landing %v, without lone pushes %v", row.Landed, row.LonePushesOntoAnIdleQueue, row.LandingsOfLonePushes, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutLone))
	}
}

func TestLiveGivesBuildsPerLandingWithoutLonePushesWithAProbeAtItsWeight(t *testing.T) {
	probe := loneCandidate("p", 1)
	probe.Kind = queue.Probe
	recs := loneTicks(nil, loneCandidate("a", 1), loneCandidate("b", 2))
	recs[0].Actions = append(recs[0].Actions, queue.Action{Do: "push", Build: probe})
	probe.Verdict = queue.Success
	last := &recs[len(recs)-1]
	last.World.Builds = append(last.World.Builds, probe)
	_, _, row := replayWindow(t, recs, 30)
	if row.Landed != 2 || row.LonePushesOntoAnIdleQueue != 1 || row.BuildsPerLanding == nil || *row.BuildsPerLanding != 1.75 || row.BuildsPerLandingWithoutLone == nil || *row.BuildsPerLandingWithoutLone != 2.5 {
		t.Fatalf("landed %d, %d lone pushes, builds per landing %v, without the lone push %v", row.Landed, row.LonePushesOntoAnIdleQueue, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutLone))
	}
}

// pushedAgain pushes the candidate of pull request 1 again onto an idle queue five minutes
// after the queue first held it, and lands it.
func pushedAgain(first queue.Recording) []queue.Recording {
	prs := []queue.PR{replayPR(1), replayPR(2)}
	again := replayTick(5, prs...)
	again.Actions = []queue.Action{{Do: "push", Build: loneCandidate("a", 1)}}
	answer := replayTick(15, prs...)
	answer.World.Builds = []queue.Build{loneCandidate("a", 1)}
	answer.World.Builds[0].Verdict = queue.Success
	land := replayTick(16, prs...)
	land.Actions = []queue.Action{{Do: "land", SHA: "a", Members: answer.World.Builds[0].Chain}}
	last := replayTick(17)
	last.World.Trunk = "a"
	return durationBuild([]queue.Recording{first, again, answer, land, last}, 3)
}

func TestLiveJudgesALonePushAtTheFirstPushItCharges(t *testing.T) {
	out := queue.Build{SHA: "out", Kind: queue.Probe, Pushed: replayStart}
	snapshot := replayTick(0, replayPR(1), replayPR(2))
	snapshot.World.Builds = []queue.Build{loneCandidate("a", 1), out}
	busy := replayTick(0, replayPR(1), replayPR(2))
	busy.World.Builds = []queue.Build{out}
	busy.Actions = []queue.Action{{Do: "push", Build: loneCandidate("a", 1)}}
	for name, first := range map[string]queue.Recording{"first known from a snapshot while another build is unanswered": snapshot, "first pushed while another build is unanswered": busy} {
		t.Run(name, func(t *testing.T) {
			_, _, row := replayWindow(t, pushedAgain(first), 30)
			if row.Landed != 1 || row.LonePushesOntoAnIdleQueue != 0 || row.LandingsOfLonePushes != 0 || row.BuildsPerLanding == nil || row.BuildsPerLandingWithoutLone == nil || *row.BuildsPerLandingWithoutLone != *row.BuildsPerLanding {
				t.Fatalf("landed %d, %d lone pushes with %d landings, builds per landing %v, without lone pushes %v", row.Landed, row.LonePushesOntoAnIdleQueue, row.LandingsOfLonePushes, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutLone))
			}
		})
	}
}
