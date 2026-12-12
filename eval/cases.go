package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/basecamp/banyan/internal/queue"
)

//go:embed cases/*.json contracts/*.json
var caseFiles embed.FS

// A Case is a world built by hand from something that happened to a real queue, and what the
// queue has to make of it. Times are in minutes. No tick crashes, and a build flakes or runs
// long only where the case says so, so a case plays the same way every time.
type Case struct {
	Name  string `json:"-"`
	Story string `json:"story"`
	Build int    `json:"build"`
	// Agents is how many builds the CI runs at once, 0 for no limit. A deleted branch's build
	// runs to its end.
	Agents int `json:"agents"`
	PRs    []struct {
		Number      int  `json:"number"`
		At          int  `json:"at"`
		Breaks      bool `json:"breaks"`      // it passes its own checks and fails the whole build
		Clashes     int  `json:"clashes"`     // it fails the whole build only together with this one
		Conflicts   bool `json:"conflicts"`   // it conflicts with the trunk until its author merges the trunk in
		Unmergeable bool `json:"unmergeable"` // git cannot merge it, for a reason that is not a conflict
		First       bool `json:"first"`       // it is labelled to go first
	} `json:"prs"`
	// Builds is what happens to the first builds the queue begins, in the order it begins them.
	Builds []struct {
		Takes  int  `json:"takes"`  // minutes, in place of the usual
		Flakes bool `json:"flakes"` // it fails though its tree is good
	} `json:"builds"`
	// Red is when the trunk fails, by the clock or until a fix lands, whatever else is built on it.
	Red []struct {
		At    int   `json:"at"`
		For   int   `json:"for"`
		Reach int   `json:"reach"` // only builds whose change holds this pull request run the job that fails
		Fixes []int `json:"fixes"` // in place of For: it lasts until one of these lands, and a tree that holds one passes
	} `json:"red"`
	// Ejected is the pull requests that must leave as culprits and never reach the trunk.
	// One git cannot merge must wait: it never lands and never leaves. Every other one must
	// land, and must never be ejected for any cause.
	Ejected []int `json:"ejected"`
	// Whole is the most whole builds the queue may begin, 0 for any number.
	Whole int `json:"whole"`
	// Stalled is the most minutes a pull request may wait on the queue with nothing landing, 0
	// for any.
	Stalled int `json:"stalled"`
	// Open says the queue does not handle this yet. It is played as any other case, and fails
	// the eval only once the queue handles it, so the mark cannot outlive its fix.
	Open bool `json:"open"`
}

// cases reads every case in eval/cases, in the order of their names.
func cases() []Case { return read("cases") }

// contracts reads every CI in eval/contracts that does what the repository's contract
// forbids. The queue is not asked to survive one. Each is played to show its line of the
// contract is needed: a queue that gets one right means the eval can't see that line broken.
func contracts() []Case { return read("contracts") }

func read(dir string) []Case {
	files, err := caseFiles.ReadDir(dir)
	if err != nil {
		panic(err)
	}
	var all []Case
	for _, f := range files {
		data, _ := caseFiles.ReadFile(path.Join(dir, f.Name()))
		c := Case{Name: strings.TrimSuffix(f.Name(), ".json")}
		dec := json.NewDecoder(strings.NewReader(string(data)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			panic(fmt.Sprintf("eval/%s/%s: %v", dir, f.Name(), err))
		}
		all = append(all, c)
	}
	return all
}

func (c Case) shape() Shape {
	minutes := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	s := Shape{Name: c.Name, Build: minutes(c.Build), Probe: minutes(c.Build) / 3, Agents: c.Agents}
	for _, pr := range c.PRs {
		s.Queue = append(s.Queue, Queued{Number: pr.Number, At: minutes(pr.At), Breaks: pr.Breaks, Clash: pr.Clashes, Conflict: pr.Conflicts, Unmergeable: pr.Unmergeable, First: pr.First})
		s.Hours = max(s.Hours, minutes(pr.At).Hours())
	}
	for _, b := range c.Builds {
		s.Script, s.Takes = append(s.Script, b.Flakes), append(s.Takes, minutes(b.Takes))
	}
	for _, r := range c.Red {
		s.Episodes = append(s.Episodes, Episode{At: minutes(r.At), For: minutes(r.For), Reach: r.Reach, NeedsFix: r.Fixes != nil, Fixes: r.Fixes})
	}
	return s
}

// play runs the case under one configuration and says what the queue got wrong.
func (c Case) play(m mutant, cfg queue.Config) []string {
	s := NewSim(c.shape(), cfg, 1)
	s.plan, s.verify, s.readiness = m.plan, m.verify, c.Stalled > 0
	s.Run()
	wrong := slices.Clone(s.Broken)
	if c.Whole > 0 && s.Whole > c.Whole {
		wrong = append(wrong, fmt.Sprintf("it began %d whole builds, where %d are enough", s.Whole, c.Whole))
	}
	if c.Stalled > 0 && len(s.Broken) == 0 {
		if longest := s.longestReadyGap(); longest > float64(c.Stalled) {
			wrong = append(wrong, fmt.Sprintf("a pull request waited %g minutes with nothing landing, where %d are allowed", longest, c.Stalled))
		}
	}
	for _, pr := range c.PRs {
		n, left := pr.Number, s.Left[pr.Number]
		switch culprit := slices.Contains(c.Ejected, n); {
		case len(s.Broken) > 0:
		case pr.Unmergeable && s.prs[n].landed:
			wrong = append(wrong, fmt.Sprintf("#%d landed, though git could not merge it", n))
		case pr.Unmergeable && left != "":
			wrong = append(wrong, fmt.Sprintf("#%d was ejected, as %s, though it waits on git", n, left))
		case pr.Unmergeable && s.prs[n].Note != "waits: "+queue.UnmergeableWait:
			wrong = append(wrong, fmt.Sprintf("#%d was left noted %q, where it waits because git could not merge it", n, s.prs[n].Note))
		case pr.Unmergeable:
		case culprit && s.holds[s.trunk][n]:
			wrong = append(wrong, fmt.Sprintf("the trunk holds #%d", n))
		case culprit && left != "culprit":
			wrong = append(wrong, fmt.Sprintf("#%d was not ejected as the culprit", n))
		case !culprit && left != "":
			wrong = append(wrong, fmt.Sprintf("#%d was ejected, as %s", n, left))
		case !culprit && !s.prs[n].landed:
			wrong = append(wrong, fmt.Sprintf("#%d did not land", n))
		}
	}
	return wrong
}

// caseConfigs are the configuration each shape ships with and each kind the invariants are
// held in.
func caseConfigs() []queue.Config {
	return append([]queue.Config{challenger["hey2"], challenger["hey-native-apps"]}, kinds...)
}

// history plays every case that is not open under each of caseConfigs. Each failure starts with
// its case's name.
func history(m mutant) []string {
	var failed []string
	for _, c := range cases() {
		if c.Open {
			continue
		}
		for _, cfg := range caseConfigs() {
			for _, w := range c.play(m, cfg) {
				failed = append(failed, fmt.Sprintf("%s, %d slots of %d, probes %v: %s", c.Name, cfg.Slots, cfg.MaxBatch, cfg.Probes, w))
			}
		}
	}
	return failed
}

// An escape is an open case as played: the first thing the queue got wrong in it, empty where
// the queue handles it under each of caseConfigs.
type escape struct {
	Name  string
	Wrong string
}

// escapes plays every open case under each of caseConfigs until one fails it.
func escapes(m mutant) []escape {
	var all []escape
	for _, c := range cases() {
		if !c.Open {
			continue
		}
		e := escape{Name: c.Name}
		for _, cfg := range caseConfigs() {
			if wrong := c.play(m, cfg); len(wrong) > 0 {
				e.Wrong = fmt.Sprintf("%d slots of %d, probes %v: %s", cfg.Slots, cfg.MaxBatch, cfg.Probes, wrong[0])
				break
			}
		}
		all = append(all, e)
	}
	return all
}

// openReport is the eval's line on the open cases, how many the queue still fails and which,
// and a line for each it now handles, whose open mark has to come off. Any of those fails the eval.
func openReport(all []escape) (line string, handled []string) {
	var still []string
	for _, e := range all {
		if e.Wrong == "" {
			handled = append(handled, fmt.Sprintf("case %s is no longer open: the queue handles it, so its open mark comes off", e.Name))
			continue
		}
		still = append(still, e.Name)
	}
	return fmt.Sprintf("open cases: %d still open %v", len(still), still), handled
}
