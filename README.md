# Banyan

A merge queue for GitHub that works with any CI.

Label a pull request and Banyan merges it onto the ones queued before it, has your CI build that merge, and fast-forwards your trunk to it once it passes. When a merge fails, Banyan finds the pull request that caused it and takes that one out, with a comment saying why. The trunk only ever moves to a commit your CI has passed.

Banyan talks to git and GitHub and nothing else. Your CI builds the branches Banyan pushes and reports a commit status, as it does for any branch. That is the whole integration, so GitHub Actions, Buildkite and anything else that posts a status work alike, and can be mixed.

## Use

```
banyan tick [--dry-run] [--record <dir>]   # land what passed, build what is next
```

A pull request joins the queue when it's labelled `merge-queue` and leaves when the label comes off. Label it `merge-queue-first` as well and it goes ahead of the rest. The `merge-queue` status on its head says where it stands: its place, what it waits on, that it landed, or that it left and why.

`banyan tick` is the queue. It stores nothing: it reads the trunk, the labelled pull requests and the branches it pushed, acts, and exits. Run it on a schedule and whenever a build begins or finishes, one at a time, from the trunk's own checkout.

## Set up

1. **CI builds `merge-queue/**` branches whole,** and reports the commit status `merge-queue/build`, or a check run of that name where `app` is set. No branch may be named `merge-queue` itself: git can't hold it beside them, and the queue's pushes are refused while it exists.
2. **A tick runs every few minutes,** with a token that can push to the trunk and to `merge-queue/**`, and write statuses, comments and labels.
3. **`.github/merge-queue.json`** holds whatever differs from the defaults:

```json
{
  "trunk": "main",
  "label": "merge-queue",
  "admit": ["ci"],
  "threads": true,
  "slots": 4,
  "max_batch": 1
}
```

`admit` names the statuses or check runs a pull request's own head must pass before it joins the queue, and `threads` keeps one out while a review thread is unresolved (the queue reads its first hundred, and one with more waits), and `reviews` keeps one out while the latest review of someone with write access requests changes, until they approve or the review is dismissed. `slots` is how many candidates build at once, and `max_batch` how many pull requests each adds. Where builds cost more than a short wait does, `gather` holds a candidate back while another is building until it would add that many. The builds that find a failure's cause run beside them: three for each pull request the red build added, all at once where `started` or `begins` is set. Set `started` to a word your CI's pending status carries once a build is running (Buildkite's says "started"), so the queue can find a failure's cause in one build time, not three; check runs need no setting. Where the context that judges a build appears only at its end, set `begins` to a context that answers once your CI has queued the build's jobs, such as a pipeline's first step. Where your CI reports as a GitHub App's check runs, set `app` to that App's database ID (`"app": 15368`): every context but the queue's own status is then read only from its check runs, and a commit status or another App's check run answers nothing. The queue's own status is always a commit status, and no build, probe, admit or begins context may share its name. Set `cancels` where your CI stops a build whose branch is deleted; otherwise a build the queue no longer wants keeps its slot until it reports. `run.Config` in `internal/run/run.go` lists every setting.

Where your CI reports each job as a context of its own and its gate answers only once every job has finished, `dooms` names the jobs whose failure fails the build, and `stood` how long a failure must stand before the queue acts on it (`"dooms": ["linux (buildkite)"], "stood": "5m"`). A candidate still building then reads failed once one of them has failed and stood that long, and the queue starts looking for the cause while the rest of the build runs. A failure is timed from when it was reported: a commit status's time, or a check run's completion. Name only jobs that fail the build: one that can fail beside a passing build, such as a publish step, would make a candidate that passes read failed. A probe and a round's build wait for their own context whatever these say, and either key alone does nothing.

Set `keep` (for example, `"keep": "3m"`) to leave a landed candidate's branch standing for at least that long after the queue marks it landed. The candidate at the trunk's tip is marked at the landing, or by the next read if that tick died first. A candidate beneath it is marked once its verdict is in. One failed or errored context is a verdict, so another still running, or one that appears later, does not hold the branch longer. Where `cancels` is set, a lower candidate still running is deleted at once, as without `keep`. A retry the trunk holds is a candidate like any other. A probe, a check and a round's build are never marked. A second mark from ticks run beside each other only lengthens the stand; ticks must run one at a time. Without `keep`, the landing push has the remote compare and delete the candidate's branch, so whatever deletes that branch first stops the landing. With `keep`, the queue compares the branch just before pushing the trunk alone, so deleting the branch between that comparison and the push does not stop the landing.

A merge says GitHub's own first line. Set `message` to `description` for it to say the pull request's title and description instead; a pull request whose words would make CI skip the commit waits until it is reworded, and so does one that matches the pattern in `reword`.

To make the queue the only way in, require `merge-queue/build` on the trunk and let only Banyan's token update it.

## How it is built

[CHARTER.md](CHARTER.md) says what must always hold and how the queue is scored. [doc/design.md](doc/design.md) says how it works. `go run ./eval` plays the planner against thousands of simulated worlds, checks every invariant, and scores it against `eval/scoreboard.tsv`. A change is kept only if the scoreboard says so.

```
go test ./...     # the planner, git and GitHub adapters, end to end against a fake GitHub
go run ./eval     # the invariants and the indicators
```
