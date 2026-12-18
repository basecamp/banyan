package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// dailyRow runs eval/daily-row for one day with a fetch, an eval and a post that are stand-ins,
// and returns its exit status and how often the post was called.
func dailyRow(t *testing.T, dir string, env ...string) (status, posts int) {
	t.Helper()
	return dailyRowOf(t, dir, "o/app", env...)
}

func dailyRowOf(t *testing.T, dir, repo string, env ...string) (status, posts int) {
	t.Helper()
	return dailyRowWith(t, dir, []string{repo, "2026-11-18"}, env...)
}

func dailyRowWith(t *testing.T, dir string, args []string, env ...string) (status, posts int) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join(dir, "daily-row")}, args...)...)
	cmd.Env = append(append(os.Environ(), "T="+dir, "BANYAN_EVAL="+filepath.Join(dir, "eval"), "BANYAN_ROWS="+filepath.Join(dir, "state")), env...)
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); ok {
		status = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("daily-row: %v\n%s", err, out)
	}
	posted, _ := os.ReadFile(filepath.Join(dir, "posts"))
	return status, strings.Count(string(posted), "\n")
}

const (
	dayTakeouts    = `{"takeouts":[],"by_class":{},"comments_read":0}`
	beforeTakeouts = `{"takeouts":[],"by_class":{},"comments_read":7}`
)

func standIns(t *testing.T) string {
	t.Helper()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	dir := t.TempDir()
	for _, name := range []string{"daily-row", "daily-row.jq"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, script := range map[string]string{
		"fetch-ticks": "#!/bin/sh\necho \"$*\" >> \"$T/fetched\"\nexit \"${FETCH_EXIT:-0}\"\n",
		"eval": "#!/bin/sh\necho \"$*\" >> \"$T/asked\"\nBEFORE_NONE='" + beforeTakeouts + "'\ncase \" $* \" in\n" +
			"*\" -takeouts \"*\" -from 2026-11-17T21:17:00Z \"*) [ \"${BEFORE_TAKEOUTS_EXIT:-0}\" = 0 ] || exit \"$BEFORE_TAKEOUTS_EXIT\"; echo \"${BEFORE_TAKEOUTS:-$BEFORE_NONE}\" ;;\n" +
			"*\" -takeouts \"*) echo '" + dayTakeouts + "' ;;\n" +
			"*\" -from 2026-11-17T21:17:00Z \"*) [ \"${BEFORE_EXIT:-0}\" = 0 ] || exit \"$BEFORE_EXIT\"; echo \"{\\\"commit\\\":\\\"$COMMIT\\\",\\\"ticks\\\":${BEFORE_TICKS:-1}$BEFORE_LIVE}\" ;;\n" +
			"*) echo \"{\\\"commit\\\":\\\"$COMMIT\\\",\\\"landed\\\":1,\\\"ticks\\\":2,\\\"red_candidates\\\":0,\\\"red_read_n\\\":0$LIVE}\" ;; esac\n",
		"post": "#!/bin/sh\ncat > /dev/null; echo x >> \"$T/posts\"; [ \"${POST_EXIT:-0}\" = 0 ] || exit \"$POST_EXIT\"; echo posted\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func exists(parts ...string) bool {
	_, err := os.Stat(filepath.Join(parts...))
	return err == nil
}

func TestDailyRowPostsADayOnceAndFailsWhenItCannot(t *testing.T) {
	dir := standIns(t)
	commit, post := "COMMIT="+strings.Repeat("a", 40), "BANYAN_ROW_POST="+filepath.Join(dir, "post")
	row, receipt := []string{dir, "state", "app", "rows", "2026-11-18.json"}, []string{dir, "state", "app", "rows", "2026-11-18.posted"}

	if status, posts := dailyRow(t, dir, commit, post, "FETCH_EXIT=3"); status != 3 || posts != 0 || exists(row...) {
		t.Fatalf("a fetch with a run still going: status %d, posts %d, row %v", status, posts, exists(row...))
	}
	if status, posts := dailyRow(t, dir, commit, post, "POST_EXIT=7"); status != 1 || posts != 1 || !exists(row...) || exists(receipt...) {
		t.Fatalf("a post that fails: status %d, posts %d, row %v, receipt %v", status, posts, exists(row...), exists(receipt...))
	}
	made, _ := os.ReadFile(filepath.Join(row...))
	if status, posts := dailyRow(t, dir, commit, post); status != 0 || posts != 2 || !exists(receipt...) {
		t.Fatalf("the next run: status %d, posts %d, receipt %v", status, posts, exists(receipt...))
	}
	if status, posts := dailyRow(t, dir, commit, post); status != 0 || posts != 2 {
		t.Fatalf("a run after the post: status %d, posts %d", status, posts)
	}
	if again, _ := os.ReadFile(filepath.Join(row...)); string(again) != string(made) {
		t.Fatal("a later run replaced the day's row")
	}
}

func TestDailyRowNeverPostsFromAnEvalThatIsNotACommit(t *testing.T) {
	dir := standIns(t)
	dirty, post := "COMMIT="+strings.Repeat("a", 40)+"+", "BANYAN_ROW_POST="+filepath.Join(dir, "post")
	if status, posts := dailyRow(t, dir, dirty, post); status != 1 || posts != 0 || exists(dir, "state", "app", "rows", "2026-11-18.json") {
		t.Fatalf("asked to post: status %d, posts %d", status, posts)
	}
	if status, posts := dailyRow(t, dir, dirty); status != 0 || posts != 0 {
		t.Fatalf("made without posting: status %d, posts %d", status, posts)
	}
	if status, posts := dailyRow(t, dir, dirty, post); status != 1 || posts != 0 {
		t.Fatalf("the row already made, asked to post: status %d, posts %d", status, posts)
	}
}

func TestDailyRowSetsAsideResultsWithAnotherHeader(t *testing.T) {
	dir := standIns(t)
	app := filepath.Join(dir, "state", "app")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "rows.tsv"), []byte("day\tcommit\tlanded\n2026-11-17\tabc\t5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, _ := dailyRow(t, dir, "COMMIT="+strings.Repeat("a", 40)); status != 0 {
		t.Fatalf("status %d", status)
	}
	kept, _ := filepath.Glob(filepath.Join(app, "rows.*.tsv"))
	now, _ := os.ReadFile(filepath.Join(app, "rows.tsv"))
	if lines := strings.Split(strings.TrimSpace(string(now)), "\n"); len(kept) != 1 || len(lines) != 2 || !strings.HasPrefix(lines[1], "2026-11-18\t") {
		t.Fatalf("set aside %v, results now:\n%s", kept, now)
	}
}

func TestDailyRowChecksEjectionsAgainstACloneAndSaysNoneForADayWithoutReds(t *testing.T) {
	dir := standIns(t)
	if status, _ := dailyRow(t, dir, "COMMIT="+strings.Repeat("a", 40), "BANYAN_CLONE=/a/clone"); status != 0 {
		t.Fatalf("status %d", status)
	}
	asked, _ := os.ReadFile(filepath.Join(dir, "asked"))
	if live := strings.Split(string(asked), "\n")[0]; !strings.Contains(live, " -clone /a/clone ") || !strings.HasSuffix(live, " -row") {
		t.Fatalf("the live score was asked with: %s", live)
	}
	row, _ := os.ReadFile(filepath.Join(dir, "state", "app", "rows", "2026-11-18.md"))
	if !strings.Contains(string(row), "| Red candidates | none |") {
		t.Fatalf("a day without a red candidate reads:\n%s", row)
	}
}

func TestDailyRowTripsOverThreePassingCandidatesThrownAwayInHeyNativeApps(t *testing.T) {
	for _, c := range []struct {
		repo, thrown, trip string
	}{
		{"basecamp/hey-native-apps", "3", ""},
		{"basecamp/hey-native-apps", "4", "4 passing candidates thrown away unlanded, over 3"},
		{"basecamp/hey2", "4", ""},
	} {
		dir := standIns(t)
		live := `LIVE=,"passing_candidates_thrown_away":` + c.thrown + `,"thrown_away_head_moved":2,"thrown_away_member_left":1`
		if status, _ := dailyRowOf(t, dir, c.repo, "COMMIT="+strings.Repeat("a", 40), live); status != 0 {
			t.Fatalf("status %d", status)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "state", filepath.Base(c.repo), "rows", "2026-11-18.md"))
		row := string(data)
		trips := ""
		for _, line := range strings.Split(row, "\n") {
			if strings.HasPrefix(line, "**Tripwires:** ") {
				trips = line
			}
		}
		line := "| Passing candidates thrown away unlanded | " + c.thrown + ": 2 with a member's head moved, 1 with a member gone from the queue |\n"
		if !strings.Contains(row, line) || strings.Contains(trips, "thrown away") != (c.trip != "") || !strings.Contains(trips, c.trip) {
			t.Fatalf("%s, %s thrown away reads:\n%s", c.repo, c.thrown, row)
		}
	}
}

func TestDailyRowShowsCandidatesDroppedWhileBuildingAndTripsOnNone(t *testing.T) {
	const thrown = `,"passing_candidates_thrown_away":4,"thrown_away_head_moved":2,"thrown_away_member_left":2`
	read := func(t *testing.T, live string) (row, trips string) {
		t.Helper()
		dir := standIns(t)
		if status, _ := dailyRowOf(t, dir, "basecamp/hey-native-apps", "COMMIT="+strings.Repeat("a", 40), "LIVE="+thrown+live); status != 0 {
			t.Fatalf("%s: status %d", live, status)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "state", "hey-native-apps", "rows", "2026-11-18.md"))
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "**Tripwires:** ") || line == "No tripwire breached." {
				trips = line
			}
		}
		return string(data), trips
	}
	_, without := read(t, "")
	for _, c := range []struct {
		live, line string
	}{
		{`,"building_candidates_dropped":3,"dropped_head_moved":2,"dropped_member_left":1,"dropped_members_still_queued":11,"dropped_longest_built_minutes":21.9`,
			"3: 2 with a member's head moved, 1 with a member gone from the queue; 11 of their pull requests stayed queued at the same head, the longest 21 min into its build"},
		{`,"building_candidates_dropped":1,"dropped_head_moved":0,"dropped_member_left":1,"dropped_members_still_queued":1,"dropped_longest_built_minutes":0`,
			"1: 0 with a member's head moved, 1 with a member gone from the queue; 1 of their pull requests stayed queued at the same head"},
		{`,"building_candidates_dropped":0,"dropped_head_moved":0,"dropped_member_left":0,"dropped_members_still_queued":0,"dropped_longest_built_minutes":0`, "none"},
		{`,"building_candidates_dropped":1,"dropped_head_moved":1,"dropped_member_left":0,"dropped_members_still_queued":1,"dropped_longest_built_minutes":null`, "1; details not measured"},
		{`,"building_candidates_dropped":1,"dropped_head_moved":1,"dropped_member_left":null,"dropped_members_still_queued":1,"dropped_longest_built_minutes":4`, "1; details not measured"},
		{`,"building_candidates_dropped":2`, "2; details not measured"},
		{``, "not measured"},
	} {
		row, trips := read(t, c.live)
		if !strings.Contains(row, "| Passing candidates thrown away unlanded | 4: 2 with a member's head moved, 2 with a member gone from the queue |\n| Candidates dropped while building | "+c.line+" |\n") || trips != without {
			t.Fatalf("dropped while building, with tripwires %q, reads:\n%s", without, row)
		}
	}
}

func TestDailyRowTripsOnNoCandidatesDroppedWhileBuilding(t *testing.T) {
	dir := standIns(t)
	live := `LIVE=,"passing_candidates_thrown_away":0,"ready_gaps_over_90":0,"queue_added_p50_minutes":1,"wrong_ejections":0,` +
		`"building_candidates_dropped":4,"dropped_head_moved":4,"dropped_member_left":0,"dropped_members_still_queued":9,"dropped_longest_built_minutes":30`
	if status, _ := dailyRowOf(t, dir, "basecamp/hey-native-apps", "COMMIT="+strings.Repeat("a", 40), live); status != 0 {
		t.Fatalf("status %d", status)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "state", "hey-native-apps", "rows", "2026-11-18.md"))
	if row := string(data); !strings.Contains(row, "| Candidates dropped while building | 4: ") || !strings.Contains(row, "\nNo tripwire breached.\n") {
		t.Fatalf("four dropped and no other tripwire reads:\n%s", row)
	}
}

func TestDailyRowGivesTheBuildTimeCountingStoppedBuildsWhereItDiffers(t *testing.T) {
	waits := `,"wait_p50_minutes":40,"wait_p90_minutes":80,"wait_p50":1.25,"wait_p90":2.5`
	for _, c := range []struct {
		live, line string
	}{
		{`,"build_median_minutes":32`, "| Ready to landed, median / p90 | 40 / 80 min (1.25 / 2.5 builds of 32 min) |\n"},
		{`,"build_median_minutes":25.94,"build_median_all_minutes":25.01`, "| Ready to landed, median / p90 | 40 / 80 min (1.25 / 2.5 builds of 25.9 min, 25 counting builds that stopped at a failed job) |\n"},
		{`,"build_median_minutes":25.94,"build_median_all_minutes":25.91`, "| Ready to landed, median / p90 | 40 / 80 min (1.25 / 2.5 builds of 25.9 min) |\n"},
		{`,"build_median_minutes":22,"build_median_all_minutes":22,"no_build_passed":true`, "| Ready to landed, median / p90 | 40 / 80 min (1.25 / 2.5 builds of 22 min, counting builds that stopped at a failed job, as none passed) |\n"},
	} {
		dir := standIns(t)
		if status, _ := dailyRow(t, dir, "COMMIT="+strings.Repeat("a", 40), "LIVE="+waits+c.live); status != 0 {
			t.Fatalf("status %d", status)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "state", "app", "rows", "2026-11-18.md"))
		if row := string(data); !strings.Contains(row, c.line) {
			t.Fatalf("%s reads:\n%s", c.live, row)
		}
	}
}

func TestDailyRowHoldsNoLimitOnBuildsPerLanding(t *testing.T) {
	for _, repo := range []string{"basecamp/hey-native-apps", "basecamp/hey2"} {
		dir := standIns(t)
		if status, _ := dailyRowOf(t, dir, repo, "COMMIT="+strings.Repeat("a", 40), `LIVE=,"builds_per_landing":2.5,"passing_candidates_thrown_away":0,"ready_gaps_over_90":0,"queue_added_p50_minutes":1,"wrong_ejections":0`); status != 0 {
			t.Fatalf("status %d", status)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "state", filepath.Base(repo), "rows", "2026-11-18.md"))
		if row := string(data); !strings.Contains(row, "| Builds per landing | 2.5 |\n") || !strings.Contains(row, "No tripwire breached") {
			t.Fatalf("%s reads:\n%s", repo, row)
		}
	}
}

func TestDailyRowGivesBuildsPerLandingWithoutLonePushesWhereTheBatchedTargetApplies(t *testing.T) {
	lone := func(without, lone, landings string) string {
		return `,"builds_per_landing_without_lone_pushes":` + without + `,"lone_pushes_onto_an_idle_queue":` + lone + `,"landings_of_lone_pushes":` + landings
	}
	for _, c := range []struct {
		repo, live, line string
	}{
		{"basecamp/hey-native-apps", lone("0.6175", "15", "15"), "| Builds per landing | 0.67; 0.62 with 15 lone pushes onto an idle queue left out (15 landings) |\n"},
		{"basecamp/hey-native-apps", lone("0.6175", "1", "0"), "| Builds per landing | 0.67; 0.62 with 1 lone push onto an idle queue left out (0 landings) |\n"},
		{"basecamp/hey-native-apps", lone("null", "3", "3"), "| Builds per landing | 0.67; no landing is left once the 3 lone pushes onto an idle queue (3 landings) are left out |\n"},
		{"basecamp/hey-native-apps", lone("null", "1", "1"), "| Builds per landing | 0.67; no landing is left once the 1 lone push onto an idle queue (1 landing) is left out |\n"},
		{"basecamp/hey-native-apps", "", "| Builds per landing | 0.67 |\n"},
		{"basecamp/hey-native-apps", lone("0.6004", "2", "2"), "| Builds per landing | 0.67; 0.601 with 2 lone pushes onto an idle queue left out (2 landings) |\n"},
		{"basecamp/hey-native-apps", lone("0.6", "2", "2"), "| Builds per landing | 0.67; 0.6 with 2 lone pushes onto an idle queue left out (2 landings) |\n"},
		{"basecamp/hey-native-apps", lone("0.5996", "2", "2"), "| Builds per landing | 0.67; 0.6 with 2 lone pushes onto an idle queue left out (2 landings) |\n"},
		{"basecamp/hey-native-apps", `,"builds_per_landing":null` + lone("null", "3", "0"), "| Builds per landing | not measured; 3 lone pushes onto an idle queue (0 landings) |\n"},
		{"basecamp/hey-native-apps", `,"builds_per_landing":null` + lone("null", "0", "0"), "| Builds per landing | not measured |\n"},
		{"basecamp/hey2", `,"builds_per_landing":null` + lone("null", "3", "0"), "| Builds per landing | not measured |\n"},
		{"basecamp/hey2", lone("0.6175", "15", "15"), "| Builds per landing | 0.67 |\n"},
	} {
		dir := standIns(t)
		if status, _ := dailyRowOf(t, dir, c.repo, "COMMIT="+strings.Repeat("a", 40), `LIVE=,"builds_per_landing":0.6682`+c.live); status != 0 {
			t.Fatalf("status %d", status)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "state", filepath.Base(c.repo), "rows", "2026-11-18.md"))
		if row := string(data); !strings.Contains(row, c.line) {
			t.Fatalf("%s reads:\n%s", c.repo, row)
		}
	}
}

func TestDailyRowGivesBuildsPerLandingWithoutBuildsDeletedBeforeTheyAnswered(t *testing.T) {
	deleted := func(without, builds, probes string) string {
		return `,"builds_per_landing_without_builds_deleted_before_they_answered":` + without + `,"builds_deleted_before_they_answered":` + builds + `,"probes_deleted_before_they_answered":` + probes
	}
	lone := `,"builds_per_landing_without_lone_pushes":0.6175,"lone_pushes_onto_an_idle_queue":15,"landings_of_lone_pushes":15`
	for _, c := range []struct {
		repo, live, before, line string
	}{
		{"o/app", deleted("0.6", "12", "0"), "", "| Builds per landing | 0.67; 0.6 with 12 builds deleted before they answered left out |\n"},
		{"o/app", deleted("0.6", "1", "0"), "", "| Builds per landing | 0.67; 0.6 with 1 build deleted before it answered left out |\n"},
		{"o/app", deleted("0.6682", "0", "0"), "", "| Builds per landing | 0.67 |\n"},
		{"o/app", "", "", "| Builds per landing | 0.67 |\n"},
		{"o/app", `,"builds_per_landing":null` + deleted("null", "3", "0"), "", "| Builds per landing | not measured |\n"},
		{"o/app", deleted("0.5", "2", "3"), "", "| Builds per landing | 0.67; 0.5 with 2 builds and 3 probes deleted before they answered left out |\n"},
		{"o/app", deleted("0.65", "0", "1"), "", "| Builds per landing | 0.67; 0.65 with 1 probe deleted before it answered left out |\n"},
		{"o/app", deleted("0.6", "1", "1"), "", "| Builds per landing | 0.67; 0.6 with 1 build and 1 probe deleted before they answered left out |\n"},
		{"o/app", `,"builds_per_landing":2.675` + deleted("1.675", "1", "0"), "", "| Builds per landing | 2.68; 1.68 with 1 build deleted before it answered left out |\n"},
		{"basecamp/hey-native-apps", lone + deleted("0.5", "4", "0"), "", "| Builds per landing | 0.67; 0.62 with 15 lone pushes onto an idle queue left out (15 landings); 0.5 with 4 builds deleted before they answered left out |\n"},
		{"o/app", "", beforeLive + deleted("0.25", "2", "0"), "| Builds per landing | 0.5; 0.25 with 2 builds deleted before they answered left out |\n"},
	} {
		dir := standIns(t)
		if c.before != "" {
			recordBefore(t, dir, c.repo)
		}
		if status, _ := dailyRowOf(t, dir, c.repo, "COMMIT="+strings.Repeat("a", 40), `LIVE=,"builds_per_landing":0.6682`+c.live, "BEFORE_LIVE="+c.before); status != 0 {
			t.Fatalf("status %d", status)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "state", filepath.Base(c.repo), "rows", "2026-11-18.md"))
		if row := string(data); !strings.Contains(row, c.line) {
			t.Fatalf("%s reads:\n%s", c.repo, row)
		}
	}
}

const (
	beforeLive = `,"landed":3,"wait_p50_minutes":40,"wait_p90_minutes":80,"wait_p50":1.25,"wait_p90":2.5,"build_median_minutes":32,` +
		`"queue_added_p50_minutes":9,"queue_added_p90_minutes":20,"queue_added_over_30":1,"split_landings":3,"unsplit_landings":0,"builds_per_landing":0.5,` +
		`"ready_gaps":2,"longest_ready_gap_minutes":95,"longest_ready_gap_from":"2026-11-17T22:00:00Z","longest_ready_gap_to":"2026-11-17T23:35:00Z","ready_gaps_over_90":1,` +
		`"red_candidates":1,"red_pull_requests":4,"red_read_n":1,"red_read_median_minutes":12,` +
		`"passing_candidates_thrown_away":5,"thrown_away_head_moved":4,"thrown_away_member_left":1,"building_candidates_dropped":3,"dropped_head_moved":3,"dropped_member_left":0,"dropped_members_still_queued":11,"dropped_longest_built_minutes":22.4,"wrong_ejections":3,"unchecked":2,` +
		`"busiest_hour_landings":9,"backlog_longest_minutes":75`
	beforeOuts = `{"takeouts":[{"at":"2026-11-17T23:00:00Z","number":7,"head":"abc","attributed":"checks","class":"own check","failed_then_passed":["build"],"landed_same_head":false},` +
		`{"at":"2026-11-17T23:30:00Z","number":7,"head":"abc","attributed":"bob","class":"bob","failed_then_passed":[],"landed_same_head":false}],` +
		`"by_class":{"own check":{"count":1}},"twice":[{"number":7,"head":"abc"}],"comments_read":40}`
	beforeTitle = "**The four hours before the window, 21:17Z on 2026-11-17 to 01:17Z on 2026-11-18**"
	beforeBlock = beforeTitle + ": 3 landings. Ready to landed took 40 minutes at the median and 80 at p90. The queue added 9 at the median and 20 at p90.\n" +
		"\n" +
		"| | |\n" +
		"|---|---|\n" +
		"| Ready to landed, median / p90 | 40 / 80 min (1.25 / 2.5 builds of 32 min) |\n" +
		"| Landings held over 30 minutes | 1 of 3 (0 more could not be split) |\n" +
		"| Builds per landing | 0.5 |\n" +
		"| Landings in the busiest hour | 9, not judged outside the day's window (the longest backlog stood 75 min) |\n" +
		"| Longest wait of a ready head with no landing | 95 min, 22:00Z to 23:35Z |\n" +
		"| Red candidates | 1, holding 4 pull requests; failed job seen to read red 12 min at the median over 1 |\n" +
		"| Passing candidates thrown away unlanded | 5: 4 with a member's head moved, 1 with a member gone from the queue |\n" +
		"| Candidates dropped while building | 3: 3 with a member's head moved, 0 with a member gone from the queue; 11 of their pull requests stayed queued at the same head, the longest 22 min into its build |\n" +
		"| Take-outs | 2: 0 blamed in a candidate, 1 own check, 0 no gate, 0 conflict, 1 bob |\n" +
		"| Of those, a failed check passed later on the same commit | 1 (1 own check) |\n"
)

func recordBefore(t *testing.T, dir, repo string) {
	t.Helper()
	ticks := filepath.Join(dir, "state", filepath.Base(repo), "ticks")
	if err := os.MkdirAll(ticks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ticks, "20261117T220000Z-0.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func sameJSON(t *testing.T, got json.RawMessage, want string) bool {
	t.Helper()
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("%s: %v", want, err)
	}
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

func TestDailyRowGivesTheFourHoursBeforeItsWindow(t *testing.T) {
	dir := standIns(t)
	recordBefore(t, dir, "o/app")
	commit := strings.Repeat("a", 40)
	env := []string{"COMMIT=" + commit, "BANYAN_CLONE=/a/clone", "BEFORE_LIVE=" + beforeLive, "BEFORE_TAKEOUTS=" + beforeOuts, "BANYAN_ROW_POST=" + filepath.Join(dir, "post")}
	rows := filepath.Join(dir, "state", "app", "rows")
	if status, posts := dailyRowWith(t, dir, []string{"o/app", "2026-11-18", "hey2"}, env...); status != 0 || posts != 1 {
		t.Fatalf("status %d, posts %d", status, posts)
	}
	made, _ := os.ReadFile(filepath.Join(rows, "2026-11-18.json"))
	var row struct {
		Made     string          `json:"made"`
		Live     json.RawMessage `json:"live"`
		Takeouts json.RawMessage `json:"takeouts"`
		Before   struct {
			From     string          `json:"from"`
			To       string          `json:"to"`
			Live     json.RawMessage `json:"live"`
			Takeouts json.RawMessage `json:"takeouts"`
		} `json:"before"`
	}
	if err := json.Unmarshal(made, &row); err != nil {
		t.Fatal(err)
	}
	if !sameJSON(t, row.Live, `{"commit":"`+commit+`","landed":1,"ticks":2,"red_candidates":0,"red_read_n":0}`) || !sameJSON(t, row.Takeouts, dayTakeouts) {
		t.Fatalf("the day's own reads changed:\n%s", made)
	}
	if row.Before.From != "2026-11-17T21:17:00Z" || row.Before.To != "2026-11-18T01:17:00Z" ||
		!sameJSON(t, row.Before.Live, `{"commit":"`+commit+`","ticks":1`+beforeLive+`}`) || !sameJSON(t, row.Before.Takeouts, beforeOuts) {
		t.Fatalf("the four hours before read:\n%s", made)
	}
	for name, want := range map[string]string{"2026-11-18.before.live.json": string(row.Before.Live), "2026-11-18.before.takeouts.json": beforeOuts} {
		if kept, _ := os.ReadFile(filepath.Join(rows, name)); !sameJSON(t, kept, want) {
			t.Fatalf("%s holds %s", name, kept)
		}
	}

	asked, _ := os.ReadFile(filepath.Join(dir, "asked"))
	lines := strings.Split(strings.TrimSpace(string(asked)), "\n")
	ticks := filepath.Join(dir, "state", "app", "ticks")
	if len(lines) != 4 || !strings.Contains(lines[0], " -like hey2 -clone /a/clone -row") ||
		lines[2] != "-live "+ticks+" -from 2026-11-17T21:17:00Z -to 2026-11-18T01:17:00Z -clone /a/clone -row" ||
		lines[3] != "-takeouts o/app -from 2026-11-17T21:17:00Z -to 2026-11-18T01:17:00Z" {
		t.Fatalf("the eval was asked:\n%s", asked)
	}

	md, _ := os.ReadFile(filepath.Join(rows, "2026-11-18.md"))
	if !strings.HasSuffix(string(md), "`aaaaaaaaaaaa`, and 0 comments.\n\n"+beforeBlock) || !strings.Contains(string(md), "\n**Tripwires:** waits of a ready head were not measured; 1 wait(s) over 90 minutes of a ready head with no landing, in the four hours before the window; "+
		"wrong ejections were not measured; 3 wrong ejection(s), in the four hours before the window; 2 landing(s) after an ejection could not be checked for a wrong one, in the four hours before the window.\n") {
		t.Fatalf("the row reads:\n%s", md)
	}

	tsv, _ := os.ReadFile(filepath.Join(dir, "state", "app", "rows.tsv"))
	want := "day\tmade\tcommit\tlanded\tready_p50_min\tready_p90_min\tadded_p50_min\tadded_p90_min\tover_30\tsplit\tbuilds_per_landing\ttakeouts\tpassed_later\tnot_read\tlongest_gap_min\twrong\tunchecked\tsim_over_live\n" +
		"2026-11-18\t" + row.Made + "\taaaaaaaaaaaa\t1\t\t\t\t\t\t\t\t0\t0\t0\t\t\t0\t///\n"
	if string(tsv) != want {
		t.Fatalf("rows.tsv reads:\n%q", tsv)
	}

	if status, posts := dailyRowWith(t, dir, []string{"o/app", "2026-11-18", "hey2"}, env...); status != 0 || posts != 1 {
		t.Fatalf("a second run: status %d, posts %d", status, posts)
	}
	if again, _ := os.ReadFile(filepath.Join(rows, "2026-11-18.json")); string(again) != string(made) {
		t.Fatal("a second run replaced the day's row")
	}
	if again, _ := os.ReadFile(filepath.Join(rows, "2026-11-18.md")); string(again) != string(md) {
		t.Fatal("a second run replaced the day's Markdown")
	}
}

func TestDailyRowFetchesTheRecordsBothWindowsReadBackOver(t *testing.T) {
	dir := standIns(t)
	if status, _ := dailyRow(t, dir, "COMMIT="+strings.Repeat("a", 40)); status != 0 {
		t.Fatalf("status %d", status)
	}
	fetched, _ := os.ReadFile(filepath.Join(dir, "fetched"))
	want := "o/app " + filepath.Join(dir, "state", "app") + " 2026-11-14T21:17:00Z 2026-11-18T21:22:00Z\n"
	if string(fetched) != want {
		t.Errorf("fetched %q, want one fetch from 72 hours before the four hours open: %q", fetched, want)
	}
}

func TestDailyRowTripsOnWaitsWrongEjectionsAndCandidatesThrownAwayOverTheFourHoursBeforeToo(t *testing.T) {
	const (
		quiet  = `,"landed":2,"builds_per_landing":0.5,"passing_candidates_thrown_away":0,"ready_gaps_over_90":0,"queue_added_p50_minutes":1,"wrong_ejections":0`
		thrown = `,"landed":2,"builds_per_landing":0.5,"passing_candidates_thrown_away":2,"ready_gaps_over_90":0,"queue_added_p50_minutes":1,"wrong_ejections":0`
		waited = `,"landed":2,"builds_per_landing":0.5,"passing_candidates_thrown_away":0,"ready_gaps_over_90":1,"queue_added_p50_minutes":1,"wrong_ejections":1,"unchecked":1`
		slow   = `,"landed":2,"builds_per_landing":0.5,"passing_candidates_thrown_away":5,"ready_gaps_over_90":0,"queue_added_p50_minutes":9,"wrong_ejections":0`
	)
	for _, c := range []struct {
		name, day, before string
		ticks             string
		trips             string
	}{
		{"nothing in either", quiet, quiet, "1", "No tripwire breached."},
		{"a wait, wrong ejections and candidates thrown away in the four hours alone", quiet, beforeLive, "1",
			"**Tripwires:** 1 wait(s) over 90 minutes of a ready head with no landing, in the four hours before the window; " +
				"5 passing candidates thrown away unlanded, over 3, in the four hours before the window; 3 wrong ejection(s), in the four hours before the window; " +
				"2 landing(s) after an ejection could not be checked for a wrong one, in the four hours before the window."},
		{"some in each", waited, beforeLive, "1",
			"**Tripwires:** 2 wait(s) over 90 minutes of a ready head with no landing, 1 of them in the four hours before the window; " +
				"5 passing candidates thrown away unlanded, over 3, in the four hours before the window; 4 wrong ejection(s), 3 of them in the four hours before the window; " +
				"3 landing(s) after an ejection could not be checked for a wrong one, 2 of them in the four hours before the window."},
		{"candidates thrown away over three only together", thrown, thrown, "1", "**Tripwires:** 4 passing candidates thrown away unlanded, over 3, 2 of them in the four hours before the window."},
		{"candidates thrown away under four together", thrown, quiet, "1", "No tripwire breached."},
		{"the day's own, and a median the four hours do not move", slow, quiet, "1",
			"**Tripwires:** minutes the queue adds at the median is 9, over 6; 5 passing candidates thrown away unlanded, over 3."},
		{"four hours no record covers", quiet, beforeLive, "0", "No tripwire breached."},
		{"four hours the eval did not measure", quiet, `,"landed":0`, "1",
			"**Tripwires:** waits of a ready head were not measured in the four hours before the window; " +
				"passing candidates thrown away were not measured in the four hours before the window; wrong ejections were not measured in the four hours before the window."},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := standIns(t)
			recordBefore(t, dir, "basecamp/hey-native-apps")
			env := []string{"COMMIT=" + strings.Repeat("a", 40), "LIVE=" + c.day, "BEFORE_LIVE=" + c.before, "BEFORE_TICKS=" + c.ticks, "BEFORE_TAKEOUTS=" + beforeOuts}
			if status, _ := dailyRowOf(t, dir, "basecamp/hey-native-apps", env...); status != 0 {
				t.Fatalf("status %d", status)
			}
			data, _ := os.ReadFile(filepath.Join(dir, "state", "hey-native-apps", "rows", "2026-11-18.md"))
			if row := string(data); !strings.Contains(row, "\n"+c.trips+"\n") || strings.Count(row, "Tripwires") > 1 {
				t.Fatalf("reads:\n%s", row)
			}
		})
	}
}

func TestDailyRowSaysWhenTheFourHoursBeforeHoldNoRecordsOrNoLanding(t *testing.T) {
	for _, c := range []struct {
		name    string
		records bool
		env     []string
		line    string
	}{
		{"no tick in the four hours", false, nil, beforeTitle + ": no records cover them.\n"},
		{"no tick the eval counts", true, []string{"BEFORE_TICKS=0"}, beforeTitle + ": no records cover them.\n"},
		{"ticks and no landing", true, []string{`BEFORE_LIVE=,"landed":0,"red_candidates":2`}, beforeTitle + ": no landings.\n"},
		{"no landing and none thrown away or dropped", true, []string{`BEFORE_LIVE=,"landed":0,"passing_candidates_thrown_away":0,"building_candidates_dropped":0`}, beforeTitle + ": no landings.\n"},
		{"no landing and candidates thrown away and dropped", true, []string{`BEFORE_LIVE=,"landed":0,"passing_candidates_thrown_away":2,"thrown_away_head_moved":1,"thrown_away_member_left":1,` +
			`"building_candidates_dropped":1,"dropped_head_moved":1,"dropped_member_left":0,"dropped_members_still_queued":2,"dropped_longest_built_minutes":9.5`},
			beforeTitle + ": no landings.\n\n| | |\n|---|---|\n" +
				"| Passing candidates thrown away unlanded | 2: 1 with a member's head moved, 1 with a member gone from the queue |\n" +
				"| Candidates dropped while building | 1: 1 with a member's head moved, 0 with a member gone from the queue; 2 of their pull requests stayed queued at the same head, the longest 9 min into its build |\n"},
		{"no landing and candidates dropped", true, []string{`BEFORE_LIVE=,"landed":0,"passing_candidates_thrown_away":0,` +
			`"building_candidates_dropped":3,"dropped_head_moved":2,"dropped_member_left":1,"dropped_members_still_queued":4,"dropped_longest_built_minutes":0`},
			beforeTitle + ": no landings.\n\n| | |\n|---|---|\n" +
				"| Passing candidates thrown away unlanded | none |\n" +
				"| Candidates dropped while building | 3: 2 with a member's head moved, 1 with a member gone from the queue; 4 of their pull requests stayed queued at the same head |\n"},
	} {
		dir := standIns(t)
		if c.records {
			recordBefore(t, dir, "o/app")
		}
		if status, _ := dailyRow(t, dir, append([]string{"COMMIT=" + strings.Repeat("a", 40)}, c.env...)...); status != 0 {
			t.Fatalf("%s: status %d", c.name, status)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "state", "app", "rows", "2026-11-18.md"))
		row := string(data)
		if !strings.HasSuffix(row, " comments.\n\n"+c.line) || strings.Count(row, "| | |") != 1+strings.Count(c.line, "| | |") {
			t.Fatalf("%s reads:\n%s", c.name, row)
		}
		asked, _ := os.ReadFile(filepath.Join(dir, "asked"))
		if strings.Contains(string(asked), "-live "+filepath.Join(dir, "state", "app", "ticks")+" -from 2026-11-17T21:17:00Z") != c.records {
			t.Fatalf("%s: the eval was asked:\n%s", c.name, asked)
		}
	}
}

func TestDailyRowIsNotMadeWhenAReadOfTheFourHoursBeforeFails(t *testing.T) {
	for _, failing := range []string{"BEFORE_EXIT=4", "BEFORE_TAKEOUTS_EXIT=5"} {
		dir := standIns(t)
		recordBefore(t, dir, "o/app")
		status, posts := dailyRow(t, dir, "COMMIT="+strings.Repeat("a", 40), "BANYAN_ROW_POST="+filepath.Join(dir, "post"), failing)
		if rows := filepath.Join(dir, "state", "app", "rows"); status == 0 || posts != 0 || exists(rows, "2026-11-18.json") || exists(rows, "2026-11-18.md") || exists(dir, "state", "app", "rows.tsv") {
			t.Fatalf("%s: status %d, posts %d", failing, status, posts)
		}
	}
}

func TestDailyRowJudgesTheBusiestHourOnlyOnADayABacklogStoodAnHour(t *testing.T) {
	clean := `,"passing_candidates_thrown_away":0,"ready_gaps_over_90":0,"queue_added_p50_minutes":1,"wrong_ejections":0`
	for _, c := range []struct {
		repo, busiest, backlog, line, trips string
	}{
		{"basecamp/hey-native-apps", "22", "179", "22 against a target of 16, judged: a backlog stood for 179 min that day", "No tripwire breached."},
		{"basecamp/hey-native-apps", "12", "67.4", "12 against a target of 16, judged: a backlog stood for 67 min that day", "**Tripwires:** 12 landings in the busiest hour of a day a backlog stood an hour, under 16."},
		{"basecamp/hey2", "11", "60", "11 against a target of 12, judged: a backlog stood for 60 min that day", "**Tripwires:** 11 landings in the busiest hour of a day a backlog stood an hour, under 12."},
		{"basecamp/hey-native-apps", "16", "90", "16 against a target of 16, judged: a backlog stood for 90 min that day", "No tripwire breached."},
		{"basecamp/hey2", "12", "90", "12 against a target of 12, judged: a backlog stood for 90 min that day", "No tripwire breached."},
		{"o/app", "2", "65", "2, with no target for this queue", "No tripwire breached."},
		{"basecamp/hey2", "5", "59.96", "5, not judged: no backlog stood for an hour (the longest stood 59 min)", "No tripwire breached."},
		{"basecamp/hey-native-apps", "0", "0", "0, not judged: no backlog stood for an hour (the longest stood 0 min)", "No tripwire breached."},
	} {
		dir := standIns(t)
		live := "LIVE=" + clean + `,"busiest_hour_landings":` + c.busiest + `,"backlog_longest_minutes":` + c.backlog
		if status, _ := dailyRowOf(t, dir, c.repo, "COMMIT="+strings.Repeat("a", 40), live); status != 0 {
			t.Fatalf("status %d", status)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "state", filepath.Base(c.repo), "rows", "2026-11-18.md"))
		row := string(data)
		want := "| Builds per landing | not measured |\n| Landings in the busiest hour | " + c.line + " |\n| Longest wait"
		if !strings.Contains(row, want) || !strings.Contains(row, "\n"+c.trips+"\n") {
			t.Fatalf("%s, %s in the busiest hour with a backlog of %s minutes, reads:\n%s", c.repo, c.busiest, c.backlog, row)
		}
	}
}

func TestDailyRowSaysWhatBecameOfTheFirstCandidateOfALandingHeldOver30Minutes(t *testing.T) {
	const held = "| Landings held over 30 minutes | "
	for _, c := range []struct {
		name, live, lines string
	}{
		{"held after failures, drops and overtakes", `,"queue_added_over_30":22,"split_landings":40,"unsplit_landings":0,"first_candidate_p90_minutes":18.14,"first_candidate_over_30":0,` +
			`"held_first_waited":0,"held_first_failed":13,"held_first_dropped":0,"held_first_passed":6,"held_first_overtaken":3,"held_first_other":0`,
			"| Ready to a first candidate, p90 | 18.1 min; 0 landings waited over 30 min for one |\n" +
				"| The 22 held over 30 min | 13 after their first candidate failed, 6 after their first candidate passed and could not land, 3 landed by a later candidate while the first still built or had just passed |\n"},
		{"every count", `,"queue_added_over_30":6,"split_landings":9,"unsplit_landings":0,"first_candidate_p90_minutes":40,"first_candidate_over_30":1,` +
			`"held_first_waited":1,"held_first_failed":1,"held_first_dropped":1,"held_first_passed":1,"held_first_overtaken":1,"held_first_other":1`,
			"| Ready to a first candidate, p90 | 40 min; 1 landing waited over 30 min for one |\n" +
				"| The 6 held over 30 min | 1 waited over 30 min for any candidate, 1 after their first candidate failed, 1 after it was dropped while building, 1 after their first candidate passed and could not land, 1 landed by a later candidate while the first still built or had just passed, 1 other |\n"},
		{"a row with the five counts from before passed was counted", `,"queue_added_over_30":5,"split_landings":9,"unsplit_landings":0,"first_candidate_p90_minutes":40,"first_candidate_over_30":1,` +
			`"held_first_waited":1,"held_first_failed":1,"held_first_dropped":1,"held_first_overtaken":1,"held_first_other":1`,
			"| Ready to a first candidate, p90 | 40 min; 1 landing waited over 30 min for one |\n"},
		{"a drop and no other", `,"queue_added_over_30":2,"split_landings":9,"unsplit_landings":0,"first_candidate_p90_minutes":12,"first_candidate_over_30":0,` +
			`"held_first_waited":0,"held_first_failed":1,"held_first_dropped":1,"held_first_passed":0,"held_first_overtaken":0,"held_first_other":0`,
			"| Ready to a first candidate, p90 | 12 min; 0 landings waited over 30 min for one |\n" +
				"| The 2 held over 30 min | 1 after their first candidate failed, 1 after it was dropped while building |\n"},
		{"a row missing only the dropped count", `,"queue_added_over_30":5,"split_landings":9,"unsplit_landings":0,"first_candidate_p90_minutes":40,"first_candidate_over_30":1,` +
			`"held_first_waited":1,"held_first_failed":1,"held_first_passed":1,"held_first_overtaken":1,"held_first_other":1`,
			"| Ready to a first candidate, p90 | 40 min; 1 landing waited over 30 min for one |\n"},
		{"nothing held over 30 minutes", `,"queue_added_over_30":0,"split_landings":9,"unsplit_landings":0,"first_candidate_p90_minutes":3.25,"first_candidate_over_30":0,` +
			`"held_first_waited":0,"held_first_failed":0,"held_first_dropped":0,"held_first_passed":0,"held_first_overtaken":0,"held_first_other":0`,
			"| Ready to a first candidate, p90 | 3.3 min; 0 landings waited over 30 min for one |\n"},
		{"an older row without the fields", `,"queue_added_over_30":4,"split_landings":9,"unsplit_landings":0`, ""},
		{"no landing split", `,"queue_added_over_30":0,"split_landings":0,"unsplit_landings":2,"first_candidate_p90_minutes":null,"first_candidate_over_30":0,` +
			`"held_first_waited":0,"held_first_failed":0,"held_first_dropped":0,"held_first_overtaken":0,"held_first_other":0`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := standIns(t)
			recordBefore(t, dir, "o/app")
			if status, _ := dailyRow(t, dir, "COMMIT="+strings.Repeat("a", 40), "LIVE="+c.live, "BEFORE_LIVE="+beforeLive+`,"first_candidate_p90_minutes":12,"first_candidate_over_30":2,`+
				`"held_first_waited":1,"held_first_failed":0,"held_first_dropped":0,"held_first_passed":0,"held_first_overtaken":0,"held_first_other":0`, "BEFORE_TAKEOUTS="+beforeOuts); status != 0 {
				t.Fatalf("status %d", status)
			}
			data, _ := os.ReadFile(filepath.Join(dir, "state", "app", "rows", "2026-11-18.md"))
			row := string(data)
			start := strings.Index(row, held)
			if start < 0 {
				t.Fatalf("no held line:\n%s", row)
			}
			after := row[start+strings.Index(row[start:], "\n")+1:]
			if !strings.HasPrefix(after, c.lines+"| Builds per landing |") || strings.Count(row, "first candidate") != strings.Count(c.lines, "first candidate") ||
				strings.Contains(row, "null") || !strings.HasSuffix(row, beforeBlock) {
				t.Fatalf("reads:\n%s", row)
			}
		})
	}
}

func TestDailyRowSaysWhenTheReplayLandedThroughARedTrunkNoFixEnded(t *testing.T) {
	sim := `,"over_live":{"wait_p50":0.1,"wait_p90":0.1,"builds_per_landing":0,"landed":0},"simulated":{"landed":1`
	for _, c := range []struct {
		name, live, line string
	}{
		{"one span", sim + `,"unplayed_red_trunk_spans":1,"unplayed_red_trunk_minutes":63.6}`, "| Red trunk no fix ended, not replayed | 1 span, 64 min of the window: the replay landed through it |\n"},
		{"two spans", sim + `,"unplayed_red_trunk_spans":2,"unplayed_red_trunk_minutes":90.2}`, "| Red trunk no fix ended, not replayed | 2 spans, 90 min of the window: the replay landed through them |\n"},
		{"none", sim + `,"unplayed_red_trunk_spans":0,"unplayed_red_trunk_minutes":0}`, ""},
		{"an older row", sim + `}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := standIns(t)
			recordBefore(t, dir, "o/app")
			if status, _ := dailyRow(t, dir, "COMMIT="+strings.Repeat("a", 40), "LIVE="+c.live, "BEFORE_LIVE="+beforeLive+sim+`,"unplayed_red_trunk_spans":3,"unplayed_red_trunk_minutes":5}`); status != 0 {
				t.Fatalf("status %d", status)
			}
			data, _ := os.ReadFile(filepath.Join(dir, "state", "app", "rows", "2026-11-18.md"))
			row := string(data)
			simulator := "| Simulator over live: median, p90, builds per landing, landings | +10%, +10%, 0%, 0% |\n"
			if !strings.Contains(row, simulator+c.line) || strings.Count(row, "| Red trunk no fix ended") != min(len(c.line), 1) {
				t.Fatalf("a row of %s reads:\n%s", c.live, row)
			}
		})
	}
}

func TestDailyRowSaysWhenClocksStoppedOnAPullRequestsOwnWait(t *testing.T) {
	waits := `,"wait_p50_minutes":20,"wait_p90_minutes":30,"wait_p50_unpaused_minutes":60,"wait_p90_unpaused_minutes":75.04`
	for _, c := range []struct {
		name, live, before, line string
	}{
		{"one", `,"paused_pull_requests":1,"paused_minutes":40`, "", "| Clocks stopped while a pull request waited on its own review threads or a hold label | 1 pull request, 40 min taken off; left on, ready to landed was 60 / 75 min |\n"},
		{"two", `,"paused_pull_requests":2,"paused_minutes":52.25`, "", "| Clocks stopped while a pull request waited on its own review threads or a hold label | 2 pull requests, 52.3 min taken off; left on, ready to landed was 60 / 75 min |\n"},
		{"a take-out alone", `,"landed":0,"paused_pull_requests":1,"paused_minutes":20`, "", "| Clocks stopped while a pull request waited on its own review threads or a hold label | 1 pull request, 20 min taken off |\n"},
		{"before the window", `,"paused_pull_requests":0,"paused_minutes":0`, `,"landed":1` + waits + `,"paused_pull_requests":1,"paused_minutes":40`, "| Clocks stopped while a pull request waited on its own review threads or a hold label | 1 pull request, 40 min taken off; left on, ready to landed was 60 / 75 min |\n"},
		{"a take-out alone before the window", `,"paused_pull_requests":0,"paused_minutes":0`, `,"paused_pull_requests":1,"paused_minutes":20`, "| Clocks stopped while a pull request waited on its own review threads or a hold label | 1 pull request, 20 min taken off |\n"},
		{"a landing with no unpaused median", `,"landed":1,"wait_p50_unpaused_minutes":null,"paused_pull_requests":1,"paused_minutes":40`, "", "| Clocks stopped while a pull request waited on its own review threads or a hold label | 1 pull request, 40 min taken off |\n"},
		{"none", `,"paused_pull_requests":0,"paused_minutes":0`, "", ""},
		{"an older row", ``, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := standIns(t)
			recordBefore(t, dir, "o/app")
			if status, _ := dailyRow(t, dir, "COMMIT="+strings.Repeat("a", 40), "LIVE="+waits+c.live, "BEFORE_LIVE="+c.before); status != 0 {
				t.Fatalf("status %d", status)
			}
			days, _ := filepath.Glob(filepath.Join(dir, "state", "app", "rows", "*.md"))
			if len(days) != 1 {
				t.Fatalf("rows: %v", days)
			}
			data, _ := os.ReadFile(days[0])
			row := string(data)
			if !strings.Contains(row, c.line) || strings.Count(row, "| Clocks stopped") != min(len(c.line), 1) {
				t.Fatalf("a row of %s reads:\n%s", c.live, row)
			}
		})
	}
}
