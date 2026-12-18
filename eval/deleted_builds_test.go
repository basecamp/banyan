package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/basecamp/banyan/internal/queue"
)

// deletedTicks pushes the build d of pull request 2 at the given minute, the first push of its
// tick when it is pushed at the opening, and candidate a of pull request 1 at the opening, on a
// queue whose CI cancels a deleted build. A record at minute deleted reads d as given and deletes
// it; a passes at the tenth minute and lands.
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
	recs = append(recs, del, answer, land, last)
	for i := range recs {
		recs[i].Config.Cancels = true
	}
	return durationBuild(recs, 5)
}

// deleting is the record that deletes d.
func deleting(recs []queue.Recording) *queue.Recording {
	for i := range recs {
		if slices.ContainsFunc(recs[i].Actions, func(a queue.Action) bool { return a.Do == "delete" }) {
			return &recs[i]
		}
	}
	panic("no record deletes a build")
}

// reading is a record at the minute that reads the builds given, on a queue whose CI cancels a
// deleted build.
func reading(minutes int, builds ...queue.Build) queue.Recording {
	r := replayTick(minutes, replayPR(1), replayPR(2))
	r.Config.Cancels = true
	r.World.Builds = builds
	return r
}

func answeredAs(b queue.Build, v queue.Verdict) queue.Build {
	b.Verdict = v
	return b
}

// leftOut fails unless the row counts the builds and probes given as deleted before they
// answered, with builds per landing and the figure without them as given.
func leftOut(t *testing.T, row liveRow, builds, probes int, perLanding, withoutThem float64) {
	t.Helper()
	if row.Landed != 1 || row.BuildsDeletedUnanswered != builds || row.ProbesDeletedUnanswered != probes ||
		row.BuildsPerLanding == nil || *row.BuildsPerLanding != perLanding || row.BuildsPerLandingWithoutDeleted == nil || *row.BuildsPerLandingWithoutDeleted != withoutThem {
		t.Fatalf("landed %d, %d builds and %d probes deleted before they answered, builds per landing %v, without them %v; want %d and %d, %v, %v",
			row.Landed, row.BuildsDeletedUnanswered, row.ProbesDeletedUnanswered, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutDeleted), builds, probes, perLanding, withoutThem)
	}
}

// buildsLine is the builds line daily-row prints for the row's builds per landing and the builds
// deleted before they answered.
func buildsLine(t *testing.T, row liveRow) string {
	t.Helper()
	data, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	live := ""
	for _, key := range []string{"builds_per_landing", "builds_deleted_before_they_answered", "probes_deleted_before_they_answered", "builds_per_landing_without_builds_deleted_before_they_answered"} {
		live += `,"` + key + `":` + string(keys[key])
	}
	dir := standIns(t)
	if status, _ := dailyRowOf(t, dir, "o/app", "COMMIT="+strings.Repeat("a", 40), "LIVE="+live); status != 0 {
		t.Fatalf("status %d", status)
	}
	md, _ := os.ReadFile(filepath.Join(dir, "state", "app", "rows", "2026-11-18.md"))
	for line := range strings.SplitSeq(string(md), "\n") {
		if strings.HasPrefix(line, "| Builds per landing |") {
			return line
		}
	}
	t.Fatalf("no builds line in:\n%s", md)
	return ""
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
		{"deleted pending before its timeout", candidate, 0, 5, 10 * time.Minute, 1, 0, 3, 2},
		{"pending at the window's end and deleted after it", candidate, 0, 40, 0, 0, 0, 3, 3},
		{"pushed before the window", candidate, -5, 5, 0, 0, 0, 2, 2},
		{"a probe deleted while pending", probe, 0, 5, 0, 0, 1, 3, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, row := replayWindow(t, deletedTicks(c.d, c.pushed, c.deleted, c.timeout), 30)
			leftOut(t, row, c.builds, c.probes, c.perLanding, c.withoutThem)
		})
	}
}

func TestLiveRemembersABuildPendingPastAnEarlierTimeout(t *testing.T) {
	a, d := loneCandidate("a", 1), loneCandidate("d", 2)
	for _, c := range []struct {
		name    string
		timeout time.Duration
	}{{"the timeout raised before the delete", 10 * time.Minute}, {"the timeout turned off before the delete", 0}} {
		t.Run(c.name, func(t *testing.T) {
			_, _, unread := replayWindow(t, deletedTicks(d, 0, 5, c.timeout), 30)
			late := reading(4, a, d)
			late.Config.Timeout = 3 * time.Minute
			_, _, row := replayWindow(t, append(deletedTicks(d, 0, 5, c.timeout), late), 30)
			leftOut(t, unread, 1, 0, 3, 2)
			leftOut(t, row, 0, 0, 3, 3)
		})
	}
}

func TestLiveCountsABuildAnsweredBeforeItsDelete(t *testing.T) {
	a, d := loneCandidate("a", 1), loneCandidate("d", 2)
	for name, v := range map[string]queue.Verdict{"failed": queue.Failure, "errored": queue.Error, "passed": queue.Success} {
		t.Run(name, func(t *testing.T) {
			recs := deletedTicks(d, 0, 5, 0)
			deleting(recs).World.Builds = []queue.Build{a}
			_, _, row := replayWindow(t, append(recs, reading(3, a, answeredAs(d, v))), 30)
			leftOut(t, row, 0, 0, 3, 3)
		})
	}
}

func TestLiveTakesABuildDeletedTwiceOffOnce(t *testing.T) {
	a, d := loneCandidate("a", 1), loneCandidate("d", 2)
	again := reading(6, a, d)
	again.Actions = []queue.Action{{Do: "delete", SHA: d.SHA}}
	_, _, row := replayWindow(t, append(deletedTicks(d, 0, 5, 0), again), 30)
	leftOut(t, row, 1, 0, 3, 2)
}

func TestLiveCountsADeletedBuildAgainOnceItAnswersInTheWindow(t *testing.T) {
	a, d := loneCandidate("a", 1), loneCandidate("d", 2)
	repushed := d
	repushed.Pushed = replayStart.Add(7 * time.Minute)
	push := reading(7, a)
	push.Actions = []queue.Action{{Do: "push", Build: repushed}}
	late := reading(40, answeredAs(repushed, queue.Success))
	late.World.Trunk = a.SHA
	for _, c := range []struct {
		name                    string
		more                    []queue.Recording
		builds                  int
		perLanding, withoutThem float64
	}{
		{"a refused delete answered in the window", []queue.Recording{reading(8, a, answeredAs(d, queue.Failure))}, 0, 3, 3},
		{"pushed again and answered in the window", []queue.Recording{push, reading(9, a, answeredAs(repushed, queue.Success))}, 0, 3, 3},
		{"pushed again and answered after the window", []queue.Recording{push, late}, 1, 3, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, row := replayWindow(t, append(deletedTicks(d, 0, 5, 0), c.more...), 30)
			leftOut(t, row, c.builds, 0, c.perLanding, c.withoutThem)
		})
	}
}

func TestLiveLeavesOutNothingWhereCIRunsADeletedBuildToItsEnd(t *testing.T) {
	recs := deletedTicks(loneCandidate("d", 2), 0, 5, 0)
	deleting(recs).Config.Cancels = false
	_, _, row := replayWindow(t, recs, 30)
	leftOut(t, row, 0, 0, 3, 3)
	if line := buildsLine(t, row); line != "| Builds per landing | 3 |" {
		t.Fatalf("builds line %q", line)
	}
}

func TestLiveGivesNoFigureWithoutALandingOrAUnit(t *testing.T) {
	unlanded := deletedTicks(loneCandidate("d", 2), 0, 5, 0)
	for i := range unlanded {
		if slices.ContainsFunc(unlanded[i].Actions, func(a queue.Action) bool { return a.Do == "land" }) {
			unlanded[i].Actions = nil
		}
	}
	a, d := loneCandidate("a", 1), loneCandidate("d", 2)
	d.Kind = queue.Probe
	opening := reading(0)
	opening.Actions = []queue.Action{{Do: "push", Build: a}, {Do: "push", Build: d}}
	del := reading(5, a, d)
	del.Actions = []queue.Action{{Do: "delete", SHA: d.SHA}}
	land := reading(11, a)
	land.Actions = []queue.Action{{Do: "land", SHA: a.SHA, Members: a.Chain}}
	last := reading(12)
	last.World.Trunk = a.SHA
	for _, c := range []struct {
		name           string
		recs           []queue.Recording
		landed         int
		builds, probes int
	}{
		{"a day with no landing", unlanded, 0, 1, 0},
		{"a day of probes with no build time", []queue.Recording{opening, del, land, last}, 1, 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, row := replayWindow(t, c.recs, 30)
			if row.Landed != c.landed || row.BuildsDeletedUnanswered != c.builds || row.ProbesDeletedUnanswered != c.probes || row.BuildsPerLanding != nil || row.BuildsPerLandingWithoutDeleted != nil {
				t.Fatalf("landed %d, %d builds and %d probes deleted before they answered, builds per landing %v, without them %v",
					row.Landed, row.BuildsDeletedUnanswered, row.ProbesDeletedUnanswered, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutDeleted))
			}
		})
	}
}

func TestLiveAddsUpTheBuildsKeptRatherThanSubtractingTheDeleted(t *testing.T) {
	a, d, p := loneCandidate("A", 1), loneCandidate("D", 2), loneCandidate("P", 2)
	p.Kind = queue.Probe
	opening := reading(0)
	opening.Actions = []queue.Action{{Do: "push", Build: a}, {Do: "push", Build: d}, {Do: "push", Build: p}}
	del := reading(5, a, d, p)
	del.Actions = []queue.Action{{Do: "delete", SHA: d.SHA}}
	land := reading(40, answeredAs(a, queue.Success))
	land.Actions = []queue.Action{{Do: "land", SHA: a.SHA, Members: a.Chain}}
	last := reading(41)
	last.World.Trunk = a.SHA
	recs := []queue.Recording{opening, del, reading(27, a, answeredAs(p, queue.Success)), land, last}
	for i := range recs {
		recs[i].Config.Timeout = 0
	}
	_, _, row := replayWindow(t, recs, 60)
	if line := buildsLine(t, row); line != "| Builds per landing | 2.68; 1.68 with 1 build deleted before it answered left out |" {
		t.Fatalf("builds line %q, builds per landing %v, without the deleted build %v", line, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutDeleted))
	}
}

func TestLiveLeavesOutADeletedProbeAtItsWeight(t *testing.T) {
	probe := loneCandidate("d", 2)
	probe.Kind = queue.Probe
	recs := deletedTicks(probe, 0, 5, 0)
	answered := loneCandidate("p", 2)
	answered.Kind = queue.Probe
	recs[0].Actions = append(recs[0].Actions, queue.Action{Do: "push", Build: answered})
	_, _, row := replayWindow(t, append(recs, reading(8, answeredAs(answered, queue.Success))), 30)
	probeMinutes, unitMinutes := 8.0, 10.0 // the unit is the later of a's 10 minutes and the timing build's 5, as the median of two
	weight := probeMinutes / unitMinutes
	if row.Landed != 1 || row.WholeBuilds != 2 || row.ProbesDeletedUnanswered != 1 ||
		math.Abs(*row.BuildsPerLanding-(2+2*weight)) > 1e-9 || math.Abs(*row.BuildsPerLandingWithoutDeleted-(2+weight)) > 1e-9 {
		t.Fatalf("landed %d, %d whole builds, %d probes deleted, builds per landing %v, without them %v; a probe weighs %v",
			row.Landed, row.WholeBuilds, row.ProbesDeletedUnanswered, measured(row.BuildsPerLanding), measured(row.BuildsPerLandingWithoutDeleted), weight)
	}
}

func TestLiveTakesALonePushThatWasDeletedOffEachFigureOnce(t *testing.T) {
	recs := deletedTicks(loneCandidate("d", 2), 0, 5, 0)
	e := loneCandidate("e", 1)
	recs[0].Actions = append(recs[0].Actions, queue.Action{Do: "push", Build: e})
	del := deleting(recs)
	del.World.Builds = append(del.World.Builds, e)
	del.Actions = append(del.Actions, queue.Action{Do: "delete", SHA: e.SHA})
	_, _, row := replayWindow(t, recs, 30)
	if row.LonePushesOntoAnIdleQueue != 1 || row.BuildsDeletedUnanswered != 2 || *row.BuildsPerLanding != 4 ||
		row.BuildsPerLandingWithoutLone == nil || *row.BuildsPerLandingWithoutLone != 3 || *row.BuildsPerLandingWithoutDeleted != 2 {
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
