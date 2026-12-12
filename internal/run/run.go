// Package run takes a tick against a real repository: it reads the world from git and
// GitHub, plans, and does what the plan says.
package run

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/basecamp/banyan/internal/git"
	"github.com/basecamp/banyan/internal/github"
	"github.com/basecamp/banyan/internal/queue"
)

// Config is a repository's queue, as its config file says it. Every field has a default.
type Config struct {
	Name     string   `json:"name"`     // The merge queue: how the queue names itself in comments
	Repo     string   `json:"repo"`     // owner/name
	Remote   string   `json:"remote"`   // origin
	Trunk    string   `json:"trunk"`    // main
	Label    string   `json:"label"`    // merge-queue
	First    string   `json:"first"`    // merge-queue-first
	Hold     string   `json:"hold"`     // merge-queue-hold
	Branches string   `json:"branches"` // merge-queue: builds are pushed to <branches>/<trunk>/<sha12>
	Status   string   `json:"status"`   // merge-queue: the queue's own context
	Build    []string `json:"build"`    // merge-queue/build: the contexts that judge a whole build
	Probe    string   `json:"probe"`    // the context that judges a probe; without one there are no probes
	Admit    []string `json:"admit"`    // the contexts a pull request's head must pass to join the chain
	Threads  bool     `json:"threads"`  // an unresolved review thread keeps a pull request out
	Reviews  bool     `json:"reviews"`  // a writer's latest review that requests changes keeps a pull request out
	Message  string   `json:"message"`  // description: a merge says the pull request's title and description, not GitHub's first line
	Reword   string   `json:"reword"`   // a pattern no title or description a merge says may hold
	Cancels  bool     `json:"cancels"`  // CI stops a build whose branch is deleted
	Started  string   `json:"started"`  // a word CI's pending status carries once the build runs; a check run says so itself
	Begins   string   `json:"begins"`   // a context that answers once CI has queued the build's jobs, where nothing says the build runs
	App      int      `json:"app"`      // the GitHub App whose check runs alone answer for every context but the queue's own status
	Slots    int      `json:"slots"`
	MaxBatch int      `json:"max_batch"`
	Gather   int      `json:"gather"` // a candidate built while another is building adds at least this many
	Timeout  string   `json:"timeout"`
	Keep     string   `json:"keep,omitzero"`
	Recheck  string   `json:"recheck"`
	Author   struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	} `json:"author"`
}

// Load reads a config file, a missing one being all defaults.
func Load(path string) (Config, error) {
	var c Config
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &c)
	} else if os.IsNotExist(err) {
		err = nil
	}
	def := func(s *string, d string) {
		if *s == "" {
			*s = d
		}
	}
	def(&c.Name, "The merge queue")
	def(&c.Remote, "origin")
	def(&c.Trunk, "main")
	def(&c.Label, "merge-queue")
	def(&c.First, c.Label+"-first")
	def(&c.Hold, c.Label+"-hold")
	def(&c.Branches, "merge-queue")
	def(&c.Status, "merge-queue")
	def(&c.Timeout, "90m")
	def(&c.Recheck, "10m")
	def(&c.Author.Name, "Banyan")
	def(&c.Author.Email, "banyan@users.noreply.github.com")
	if len(c.Build) == 0 {
		c.Build = []string{c.Status + "/build"}
	}
	if c.Slots == 0 {
		c.Slots = 4
	}
	if c.MaxBatch == 0 {
		c.MaxBatch = 1
	}
	if err == nil && c.Message != "" && c.Message != "description" {
		err = fmt.Errorf("%s: message is %q, and may only be description", path, c.Message)
	}
	if _, bad := regexp.Compile(c.Reword); err == nil && bad != nil {
		err = fmt.Errorf("%s: reword: %w", path, bad)
	}
	if err == nil && c.App < 0 {
		err = fmt.Errorf("%s: app is %d, and may not be negative", path, c.App)
	}
	if err == nil && (c.Status == c.Probe || c.Status == c.Begins || slices.Contains(c.Build, c.Status) || slices.Contains(c.Admit, c.Status)) {
		err = fmt.Errorf("%s: status %q may not also be a build, probe, admit or begins context", path, c.Status)
	}
	if err == nil && c.Keep != "" {
		d, bad := time.ParseDuration(c.Keep)
		if bad != nil {
			err = fmt.Errorf("%s: keep: %w", path, bad)
		} else if d < 0 {
			err = fmt.Errorf("%s: keep is %q, and may not be negative", path, c.Keep)
		}
	}
	return c, err
}

func (c Config) names() github.Names {
	n := github.Names{Trunk: c.Trunk, Label: c.Label, First: c.First, Hold: c.Hold, Status: c.Status,
		Admit: c.Admit, App: c.App, Threads: c.Threads, Reviews: c.Reviews, Message: c.Message == "description"}
	if c.Reword != "" {
		n.Reword = regexp.MustCompile(c.Reword)
	}
	return n
}

func (c Config) dials() queue.Config {
	timeout, _ := time.ParseDuration(c.Timeout)
	recheck, _ := time.ParseDuration(c.Recheck)
	keep, _ := time.ParseDuration(c.Keep)
	return queue.Config{Slots: c.Slots, MaxBatch: c.MaxBatch, Gather: c.Gather, Probes: c.Probe != "", Cancels: c.Cancels, Timeout: timeout, Recheck: recheck, Keep: keep}
}

// Queue is one repository's queue, ready to tick.
type Queue struct {
	Config
	Git *git.Repo
	Hub *github.Client
	Now func() time.Time
	// Log takes one JSON line per action, and Record, where set, is the folder each tick's
	// recording is written to.
	Log    io.Writer
	Record string
	DryRun bool
	// refused is the landing the remote refused earlier in this tick, and ejected the pull
	// requests it already took out.
	refused queue.SHA
	ejected map[int]bool
}

// New is the queue of the clone at dir.
func New(c Config, dir, api, token string) *Queue {
	q := &Queue{Config: c, Now: time.Now, Log: os.Stdout,
		Hub: &github.Client{API: api, Repo: c.Repo, Token: token},
		Git: &git.Repo{Dir: dir, Remote: c.Remote, Trunk: c.Trunk, Lane: c.Branches, Keep: c.dials().Keep > 0, Name: c.Author.Name, Email: c.Author.Email, Token: token}}
	q.Git.Pushed = func(sha queue.SHA) bool {
		seen, err := q.Hub.Pushed(sha, c.Status)
		if err != nil {
			panic(err) // a tick that cannot tell must not guess: Tick recovers and fails
		}
		return seen
	}
	return q
}

// Read is the world as git and GitHub hold it now, with what the executor needs beside it.
type Read struct {
	World    queue.World
	Pulls    map[int]github.Pull
	Statuses map[queue.SHA]map[string]github.Status
}

func (q *Queue) Read() (*Read, error) {
	pulls, err := q.Hub.Queue(q.names())
	if err != nil {
		return nil, err
	}
	var numbers []int
	for _, p := range pulls {
		if !q.ejected[p.Number] {
			numbers = append(numbers, p.Number)
		}
	}
	trunk, heads, err := q.Git.Fetch(numbers)
	if err != nil {
		return nil, err
	}
	r := &Read{World: queue.World{Now: q.Now(), Trunk: trunk, Repo: q.Git}, Pulls: map[int]github.Pull{}}
	for _, p := range pulls {
		if q.ejected[p.Number] || q.Git.Holds(trunk, p.Head) {
			continue // it has left the queue or landed, and GitHub has yet to say so
		}
		matches := heads[p.Number] == p.Head
		if !matches && p.HeadBranch != "" {
			head, err := q.Git.FetchBranch(p.HeadBranch)
			if err != nil {
				return nil, err
			}
			matches = head == p.Head
		}
		if !matches {
			p.Wait = "its newest push is still arriving"
		}
		r.Pulls[p.Number] = p
		pr := p.PR
		if pr.Queued.IsZero() {
			// A pull request whose queue time cannot be read must never sort first.
			pr.Queued = r.World.Now
		}
		r.World.PRs = append(r.World.PRs, pr)
	}
	builds, err := q.Git.Builds(trunk)
	if err != nil {
		return nil, err
	}
	var shas []queue.SHA
	for _, b := range builds {
		shas = append(shas, b.SHA)
	}
	if r.Statuses, err = q.Hub.Commits(q.names(), shas); err != nil {
		return nil, err
	}
	for _, b := range builds {
		st := r.Statuses[b.SHA]
		contexts := q.Build
		if b.Kind == queue.Probe {
			contexts = []string{q.Probe}
		}
		b.Verdict, _ = github.Verdict(st, contexts)
		for name, s := range st {
			if name == q.Status || slices.Contains(contexts, name) || strings.ContainsFunc(name, unicode.IsControl) {
				continue
			}
			switch s.State {
			case queue.Failure:
				b.Failed = append(b.Failed, name)
			case queue.Success:
				b.Passed = append(b.Passed, name)
			}
		}
		slices.Sort(b.Failed)
		slices.Sort(b.Passed)
		b.Pushed = st[q.Status].At
		for _, c := range contexts {
			s := st[c]
			if s.State == queue.Pending && (s.Running || q.Started != "" && strings.Contains(s.Description, q.Started)) {
				b.Started = earlier(b.Started, s.At)
			}
		}
		if s, ok := st[q.Begins]; ok && (s.Running || s.State == queue.Success || s.State == queue.Failure) {
			b.Started = earlier(b.Started, s.At)
		}
		if _, marked := st[q.Status]; !marked {
			// A tick died between its push and its mark. The wait starts now.
			b.Pushed = q.Now()
			if !q.DryRun {
				if err := q.Hub.SetStatus(b.SHA, q.Status, queue.Pending, describe(b), ""); err != nil {
					return nil, err
				}
			}
		}
		if q.dials().Keep > 0 && b.Kind == queue.Candidate && b.Round == 0 && q.Git.Holds(trunk, b.SHA) {
			if st[q.Status].State == queue.Success {
				b.Landed = st[q.Status].At
			} else if b.SHA == trunk || b.Verdict != queue.Pending {
				if !q.DryRun {
					if err := q.Hub.SetStatus(b.SHA, q.Status, queue.Success, "landed", ""); err != nil {
						return nil, err
					}
				}
				b.Landed = r.World.Now
			}
		}
		r.World.Builds = append(r.World.Builds, b)
	}
	return r, nil
}

// earlier is the earlier of two times a build is said to have begun, zero being no time.
func earlier(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

func describe(b queue.Build) string {
	var ns []string
	for _, m := range b.Chain {
		ns = append(ns, fmt.Sprintf("#%d", m.Number))
	}
	what := map[queue.Kind]string{queue.Candidate: "candidate", queue.Check: "check", queue.Probe: "probe"}[b.Kind]
	if len(ns) == 0 {
		return what + " of the trunk alone"
	}
	return what + " of " + strings.Join(ns, ", ")
}

// Tick says what landed unsaid, then does the queue's work. A landing it could not say fails
// the tick and keeps it from none of that work, unless GitHub is failing or limiting the queue.
func (q *Queue) Tick() (err error) {
	var unsaid error
	defer func() {
		if p := recover(); p != nil {
			err = both(fmt.Errorf("the tick stopped: %v", p), unsaid)
		}
		if err != nil {
			fmt.Fprintf(q.Log, "{\"error\":%q}\n", err.Error())
		}
		if len(q.Hub.Spent) > 0 {
			line, _ := json.Marshal(map[string]any{"github": q.Hub.Spent})
			fmt.Fprintln(q.Log, string(line))
		}
	}()
	unsaid = q.settle()
	if github.Unavailable(unsaid) {
		return unsaid
	}
	return both(q.work(), unsaid)
}

// both is a and b where both failed, or the one that did.
func both(a, b error) error {
	if a == nil || b == nil {
		return cmp.Or(a, b)
	}
	return fmt.Errorf("%w; %w", a, b)
}

// work reads, plans and acts until the plan is empty: a landing changes the world, so it
// reads it again and goes on, six times at most. It fails naming each pull request it passed
// over as git could not merge it, alongside whatever else failed or stopped it.
func (q *Queue) work() (err error) {
	q.refused, q.ejected = "", map[int]bool{}
	var passed []queue.Unmerged
	defer func() {
		var whys []string
		for _, u := range passed {
			whys = append(whys, fmt.Sprintf("#%d was passed over, as %s: %v", u.Number, queue.UnmergeableWait, u))
		}
		var over error
		if len(whys) > 0 {
			over = errors.New(strings.Join(whys, "; "))
		}
		if p := recover(); p != nil {
			if over == nil {
				panic(p)
			}
			panic(fmt.Errorf("%v; %w", p, over))
		}
		err = both(err, over)
	}()
	for pass := 0; pass < 6; pass++ {
		r, err := q.Read()
		if err != nil {
			return err
		}
		rec, over := q.plan(r)
		if over != nil && !slices.ContainsFunc(passed, func(u queue.Unmerged) bool { return u.Number == over.Number }) {
			passed = append(passed, *over)
		}
		if q.Record != "" {
			data, _ := json.MarshalIndent(rec, "", " ")
			name := fmt.Sprintf("%s-%d.json", r.World.Now.UTC().Format("20060102T150405Z"), pass)
			if err := os.WriteFile(filepath.Join(q.Record, name), data, 0o644); err != nil {
				return err
			}
		}
		for _, a := range rec.Actions {
			line, _ := json.Marshal(struct {
				At time.Time `json:"at"`
				queue.Action
			}{r.World.Now.UTC(), a})
			fmt.Fprintln(q.Log, string(line))
			if q.DryRun {
				continue
			}
			if err := q.apply(r, a); err != nil {
				err = fmt.Errorf("%s: %w", a.Do, err)
				q.stopped(r, err)
				return err
			}
		}
		if len(rec.Actions) == 0 || q.DryRun {
			break
		}
	}
	return nil
}

// plan is the pass's plan. A pull request git could not merge that no build holds is passed
// over, and the plan is made again without it. One a pass: a second is a fault of git's or the
// network's, which reaches every pull request and stops the tick before this pass acts.
func (q *Queue) plan(r *Read) (*queue.Recording, *queue.Unmerged) {
	rec, over := record(r.World, q.dials())
	if over == nil {
		return rec, nil
	}
	// Waiting would take the pull request out of every build that holds it, and the builds of
	// the pull requests behind it with them.
	for _, b := range r.World.Builds {
		if slices.ContainsFunc(b.Chain, func(m queue.Member) bool { return m.Number == over.Number && m.Head == over.Head }) {
			panic(fmt.Errorf("a build holds #%d at %s, which git could not merge: %w", over.Number, over.Head, *over))
		}
	}
	for i, pr := range r.World.PRs {
		if pr.Number == over.Number {
			r.World.PRs[i].Unmergeable = true
		}
	}
	rec, again := func() (*queue.Recording, *queue.Unmerged) {
		// Whatever stops the plan made again, the stop says which refusal came before it.
		defer func() {
			if p := recover(); p != nil {
				panic(fmt.Errorf("%v; after git could not merge #%d: %w", p, over.Number, *over))
			}
		}()
		return record(r.World, q.dials())
	}()
	if again != nil {
		panic(fmt.Errorf("git could not merge #%d: %v; nor #%d: %v", over.Number, over, again.Number, again))
	}
	line, _ := json.Marshal(map[string]any{"unmerged": over.Number, "head": over.Head, "why": over.Error()})
	fmt.Fprintln(q.Log, string(line))
	return rec, over
}

// record plans the world, and returns the merge git could not make in place of a plan.
func record(w queue.World, c queue.Config) (rec *queue.Recording, over *queue.Unmerged) {
	defer func() {
		if p := recover(); p != nil {
			u, ok := p.(queue.Unmerged)
			if !ok {
				panic(p)
			}
			over = &u
		}
	}()
	return queue.Record(w, c), nil
}

// reason is the line of an error that says why: the rule a remote names as it refuses a push,
// as GitHub lists them, or else its last line.
func reason(why error) string {
	lines := strings.Split(strings.TrimSpace(why.Error()), "\n")
	for _, line := range lines {
		if rule, ok := strings.CutPrefix(strings.TrimSpace(line), "remote: - "); ok {
			before, _, _ := strings.Cut(lines[0], ":")
			return before + ": " + strings.TrimSpace(rule)
		}
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

// stopped says on every queued pull request why the queue could not go on, once: the next
// tick that can act writes its place over it.
func (q *Queue) stopped(r *Read, why error) {
	if github.Unavailable(why) {
		return
	}
	text := "the queue is stopped: " + reason(why)
	if len(text) > 140 {
		text = text[:140]
	}
	for _, pr := range r.World.PRs {
		if pr.Note != text {
			if err := q.Hub.SetStatus(pr.Head, q.Status, queue.Pending, text, ""); github.Unavailable(err) {
				return
			}
		}
	}
}

func (q *Queue) apply(r *Read, a queue.Action) error {
	pr := r.Pulls[a.PR]
	switch a.Do {
	case "note":
		return q.Hub.SetStatus(pr.Head, q.Status, queue.Pending, a.Text, "")
	case "push":
		if err := q.Git.Push(a.Build.SHA); err != nil {
			return err
		}
		return q.Hub.SetStatus(a.Build.SHA, q.Status, queue.Pending, describe(a.Build), "")
	case "delete":
		return q.Git.Delete(a.SHA)
	case "eject":
		return q.eject(r, pr, a)
	case "land":
		return q.land(a)
	}
	return fmt.Errorf("the plan asked for %q, which nothing does", a.Do)
}

// eject says why on the pull request, ends its status and takes its labels off, in that
// order: the queue label is what keeps it in the world, so a tick that dies part way ejects again.
func (q *Queue) eject(r *Read, pr github.Pull, a queue.Action) error {
	at := pr.Head
	name := q.Name
	if name == "" {
		name = "The merge queue"
	}
	body := fmt.Sprintf("%s took this pull request out of the queue (cause: %s), judging its head %s: %s.", name, a.Cause, at, a.Text)
	link := ""
	for i, sha := range a.Evidence {
		what := "failed with it"
		if i == 0 {
			what = "passed without it"
		}
		// The build that judged it: with several, the one that failed it.
		url, want := "", queue.Failure
		if i == 0 {
			want = queue.Success
		}
		for _, c := range append(slices.Clone(q.Build), q.Probe) {
			if s := r.Statuses[sha][c]; s.URL != "" && (url == "" || s.State == want) {
				url = s.URL
			}
		}
		if url == "" {
			url = fmt.Sprintf("`%.12s`", sha)
		} else if i > 0 {
			link = url
		}
		body += fmt.Sprintf("\n- %s: %s", what, url)
	}
	body += "\n\nFix it and queue it again. If the failure isn't this pull request's, queue it again as it is."
	marker := fmt.Sprintf("<!-- %s eject %s attributed=%s -->", q.Status, at, a.Cause)
	if err := q.Hub.Comment(pr.Number, body, marker, pr.Queued); err != nil {
		return err
	}
	if err := q.Hub.SetStatus(at, q.Status, queue.Failure, "left the queue: "+a.Text, link); err != nil {
		return err
	}
	if pr.First && q.First != q.Label {
		if err := q.Hub.Unlabel(pr.Number, q.First); err != nil {
			return err
		}
	}
	if err := q.Hub.Unlabel(pr.Number, q.Label); err != nil {
		return err
	}
	if q.ejected != nil {
		q.ejected[pr.Number] = true
	}
	return nil
}

// land reads the world once more and moves the trunk only if the landing still holds there.
// A landing the world refuses, or the remote refuses once, is not an error: the next pass plans
// again. One the remote refuses twice in a tick lost no race, and stops the queue.
func (q *Queue) land(a queue.Action) error {
	r, err := q.Read()
	if err != nil {
		return err
	}
	if err := queue.Verify(r.World, a); err != nil {
		fmt.Fprintf(q.Log, "{\"skipped\":%q}\n", err.Error())
		return nil
	}
	if err := q.Git.Land(a.SHA); err != nil {
		fmt.Fprintf(q.Log, "{\"refused\":%q}\n", err.Error())
		if q.refused != a.SHA {
			q.refused = a.SHA
			return nil
		}
		return err
	}
	if err := q.Hub.SetStatus(a.SHA, q.Status, queue.Success, "landed", ""); err != nil {
		return err
	}
	for _, m := range a.Members {
		if err := q.Hub.SetStatus(m.Head, q.Status, queue.Success, fmt.Sprintf("landed as %.12s", a.SHA), ""); err != nil {
			return err
		}
	}
	return nil
}

// settle says a pull request landed where no tick has: the one that landed it died before
// saying so, or it was merged with the label on by something else.
func (q *Queue) settle() error {
	landed, err := q.Hub.Landed(q.names())
	if err != nil || q.DryRun {
		return err
	}
	for _, p := range landed {
		if p.Merged && p.Statuses[q.Status].State != queue.Success {
			if err := q.Hub.SetStatus(p.Head, q.Status, queue.Success, "landed", ""); err != nil {
				return err
			}
		}
	}
	return nil
}
