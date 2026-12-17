package main

import (
	"testing"
	"time"

	"github.com/basecamp/banyan/internal/queue"
)

// deletedTicks pushes the build d of pull request 2 at the given minute, the first push of its
// tick when it is pushed at the opening, and candidate a of pull request 1 at the opening. A
// record at minute deleted reads d as given and deletes it; a passes at the tenth minute and lands.
func deletedTicks(d queue.Build, pushed, deleted int, timeout time.Duration) []queue.Recording {
	prs := []queue.PR{replayPR(1), replayPR(2)}
	a := loneCandidate("a", 1)
	d.Pushed = replayStart.Add(time.Duration(pushed) * time.Minute)
	opening := replayTick(0, prs...)
	opening.Actions = []queue.Action{{Do: "push", Build: a}}
	recs := []queue.Recording{opening}
	if push := (queue.Action{Do: "push", Build: d}); pushed == 0 {
		opening.Actions = append([]queue.Action{push}, opening.Actions...)
		recs[0] = opening
	} else {
		early := replayTick(pushed, prs...)
		early.Actions = []queue.Action{push}
		recs = append(recs, early)
	}
	del := replayTick(deleted, prs...)
	del.Config.Timeout = timeout
	pending := a
	del.World.Builds, del.Actions = []queue.Build{pending, d}, []queue.Action{{Do: "delete", SHA: d.SHA}}
	answer := replayTick(10, prs...)
	a.Verdict = queue.Success
	answer.World.Builds = []queue.Build{a}
	land := replayTick(11, prs...)
	land.Actions = []queue.Action{{Do: "land", SHA: a.SHA, Members: a.Chain}}
	last := replayTick(12)
	last.World.Trunk = a.SHA
	return durationBuild(append(recs, del, answer, land, last), 5)
}

func TestLiveLeavesOutBuildsDeletedBeforeTheyAnswered(t *testing.T) {
	candidate := loneCandidate("d", 2)
	failed, errored, probe := candidate, candidate, candidate
	failed.Verdict, errored.Verdict, probe.Kind = queue.Failure, queue.Error, queue.Probe
	for _, c := range []struct {
		name                    string
		d                       queue.Build
		pushed, deleted         int
		timeout                 time.Duration
		builds, probes          int
		perLanding, withoutThem float64
	}{
		{"deleted while pending", candidate, 0, 5, 0, 1, 0, 3, 2},
		{"deleted by the record that reads its failure", failed, 0, 5, 0, 0, 0, 3, 3},
		{"deleted after it errored", errored, 0, 5, 0, 0, 0, 3, 3},
		{"deleted pending past the timeout", candidate, 0, 5, 3 * time.Minute, 0, 0, 3, 3},
		{"pending at the window's end and deleted after it", candidate, 0, 40, 0, 0, 0, 3, 3},
		{"pushed before the window", candidate, -5, 5, 0, 0, 0, 2, 2},
		{"a probe deleted while pending", probe, 0, 5, 0, 0, 1, 3, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, row := replayWindow(t, deletedTicks(c.d, c.pushed, c.deleted, c.timeout), 30)
			if row.Landed != 1 || row.BuildsDeletedUnanswered != c.builds || row.ProbesDeletedUnanswered != c.probes ||
				row.BuildsPerLanding == nil || *row.BuildsPerLanding != c.perLanding || row.BuildsPerLandingWithoutDeleted == nil || *row.BuildsPerLandingWithoutDeleted != c.withoutThem {
				t.Fatalf("landed %d, %d builds and %d probes deleted before they answered, builds per landing %v, without them %v; want %d and %d, %v, %v",
					row.Landed, row.BuildsDeletedUnanswered, row.ProbesDeletedUnanswered, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutDeleted), c.builds, c.probes, c.perLanding, c.withoutThem)
			}
		})
	}
}

func TestLiveLeavesOutADeletedProbeAtItsWeight(t *testing.T) {
	probe := loneCandidate("d", 2)
	probe.Kind = queue.Probe
	recs := deletedTicks(probe, 0, 5, 0)
	answered := loneCandidate("p", 2)
	answered.Kind = queue.Probe
	recs[0].Actions = append(recs[0].Actions, queue.Action{Do: "push", Build: answered})
	answered.Verdict = queue.Success
	recs[len(recs)-1].World.Builds = append(recs[len(recs)-1].World.Builds, answered)
	_, _, row := replayWindow(t, recs, 30)
	weight := (*row.BuildsPerLanding - float64(row.WholeBuilds)) / 2
	if row.Landed != 1 || row.ProbesDeletedUnanswered != 1 || weight == 1 || weight <= 0 || *row.BuildsPerLandingWithoutDeleted != float64(row.WholeBuilds)+weight {
		t.Fatalf("landed %d, %d whole builds, %d probes deleted, builds per landing %v, without them %v, a probe's weight %v",
			row.Landed, row.WholeBuilds, row.ProbesDeletedUnanswered, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutDeleted), weight)
	}
}

func TestLiveTakesALonePushThatWasDeletedOffEachFigureOnce(t *testing.T) {
	_, _, row := replayWindow(t, deletedTicks(loneCandidate("d", 2), 0, 5, 0), 30)
	if row.LonePushesOntoAnIdleQueue != 1 || row.BuildsDeletedUnanswered != 1 || *row.BuildsPerLanding != 3 ||
		row.BuildsPerLandingWithoutLone == nil || *row.BuildsPerLandingWithoutLone != 2 || *row.BuildsPerLandingWithoutDeleted != 2 {
		t.Fatalf("%d lone pushes, %d deleted before they answered, builds per landing %v, without lone pushes %v, without deleted builds %v",
			row.LonePushesOntoAnIdleQueue, row.BuildsDeletedUnanswered, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutLone), measured(row.BuildsPerLandingWithoutDeleted))
	}
}

func TestLiveDecidesADeletedBuildWithinTheWindow(t *testing.T) {
	recs := deletedTicks(loneCandidate("d", 2), 0, 5, 0)
	_, _, alone := replayWindow(t, recs, 30)
	late := replayTick(40)
	late.World.Trunk = "a"
	answered := loneCandidate("d", 2)
	answered.Verdict = queue.Failure
	late.World.Builds = []queue.Build{answered}
	_, _, again := replayWindow(t, append(recs, late), 30)
	if alone.BuildsDeletedUnanswered != 1 || again.BuildsDeletedUnanswered != 1 || *again.BuildsPerLandingWithoutDeleted != *alone.BuildsPerLandingWithoutDeleted {
		t.Fatalf("deleted before they answered %d, %d once a verdict is read after the window; without them %v, %v",
			alone.BuildsDeletedUnanswered, again.BuildsDeletedUnanswered, measured(alone.BuildsPerLandingWithoutDeleted), measured(again.BuildsPerLandingWithoutDeleted))
	}
}
