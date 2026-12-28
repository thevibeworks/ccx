#!/usr/bin/env python3
"""A made-up ~/.claude for the README's pictures: demo.py <dir> <data dir>.

Nobody's transcripts belong in a repository, so these are invented. One
session is told in full (RETRY); the others are a line each in OTHERS. Times
count back from now, so the newest session is always live.
"""
import json
import os
import sys
import uuid
from datetime import datetime, timedelta, timezone

NOW = datetime.now(timezone.utc)
HOME = "/home/sam/src/"


def usage(n, out=900):
    return {"input_tokens": 12, "output_tokens": out, "cache_read_input_tokens": 38000 + 2600 * n, "cache_creation_input_tokens": 2600,
            "cache_creation": {"ephemeral_1h_input_tokens": 2600}}


# Two people's accounts. What a session ran on is in its transcript, and
# cctrace saw most of them on the wire.
SAM = ("5a5a5a5a-0000-4000-8000-000000000001/5a5a5a5a-0000-4000-8000-000000000002", "sam@orchard.example", "max 20x")
KIOSK = ("c1c1c1c1-0000-4000-8000-000000000001/c1c1c1c1-0000-4000-8000-000000000002", "kiosk-team@orchard.example", "team")
RUNS = {}


class Session:
    def __init__(self, root, workspace, title, model, minutes_ago, length):
        self.cwd, self.model = HOME + workspace, model
        self.id = str(uuid.uuid5(uuid.NAMESPACE_URL, title))
        self.dir = os.path.join(root, "projects", self.cwd.replace("/", "-"))
        self.at = NOW - timedelta(minutes=minutes_ago, seconds=length)
        self.account = (KIOSK if workspace in ("kiosk-firmware", "tidewater-site") else SAM)[0]
        org, user = self.account.split("/")
        self.lines, self.n = [{"type": "ai-title", "aiTitle": title}, {"type": "session-owner", "organizationUuid": org, "accountUuid": user}], 0

    def tick(self, seconds):
        self.at += timedelta(seconds=seconds)

    def put(self, kind, message, **more):
        self.n += 1
        self.lines.append({"type": kind, "uuid": f"{self.id[:8]}-{self.n}", "timestamp": self.at.strftime("%Y-%m-%dT%H:%M:%S.000Z"),
                           "cwd": self.cwd, "gitBranch": "main", "version": "2.1.300", "message": message, **more})

    def ask(self, text):
        self.put("user", {"role": "user", "content": text})
        self.tick(4)

    def step_in(self, text):
        """What is typed while the agent works goes into the transcript as an attachment."""
        self.put("attachment", None, attachment={"type": "queued_command", "prompt": text, "commandMode": "prompt", "origin": {"kind": "human"}})
        del self.lines[-1]["message"]

    def step(self, words, calls=(), out=900):
        """calls: (tool, input, seconds, result, failed, extra)"""
        rid = f"r{self.id[:4]}{self.n}"
        blocks = [{"type": "text", "text": words}] if words else []
        ids = []
        for i, call in enumerate(calls):
            ids.append(f"{rid}-{i}")
            blocks.append({"type": "tool_use", "id": ids[-1], "name": call[0], "input": call[1]})
        self.put("assistant", {"id": rid, "model": self.model, "content": blocks, "stop_reason": "tool_use" if calls else "end_turn", "usage": usage(self.n, out)})
        for tid, (_, _, seconds, result, failed, extra) in zip(ids, calls):
            if result is None:
                continue  # still running, or waiting for an answer
            self.tick(seconds)
            self.put("user", {"content": [{"type": "tool_result", "tool_use_id": tid, "content": result, "is_error": failed}]}, **extra)
        self.tick(5)

    def agent(self, agent_id, prompt, steps):
        folder = os.path.join(self.dir, self.id, "subagents")
        os.makedirs(folder, exist_ok=True)
        sub = Session.__new__(Session)
        sub.__dict__.update(cwd=self.cwd, model=self.model, id=agent_id + self.id[:8], dir="", at=self.at, lines=[], n=0)
        sub.ask(prompt)
        for words, calls in steps:
            sub.step(words, calls)
        with open(os.path.join(folder, f"agent-{agent_id}.jsonl"), "w") as f:
            f.writelines(json.dumps({**line, "isSidechain": True, "agentId": agent_id}) + "\n" for line in sub.lines)

    def save(self):
        os.makedirs(self.dir, exist_ok=True)
        path = os.path.join(self.dir, self.id + ".jsonl")
        with open(path, "w") as f:
            f.writelines(json.dumps(line, ensure_ascii=False) + "\n" for line in self.lines)
        os.utime(path, (self.at.timestamp(),) * 2)
        if self.cwd != HOME + "fieldnotes":  # these ran without cctrace
            RUNS[self.id] = self.account


def call(tool, given, seconds=1, result="ok", failed=False, **extra):
    return tool, given, seconds, result, failed, extra


def read(path, text, seconds=1):
    return call("Read", {"file_path": f"{HOME}orchard/{path}"}, seconds, text)


def bash(command, seconds, result, failed=False):
    return call("Bash", {"command": command}, seconds, result, failed)


def edit(path, old, new):
    return call("Edit", {"file_path": f"{HOME}orchard/{path}", "old_string": old, "new_string": new}, 1)


QUEUE = """func (q *Queue) Fail(j Job, err error) {
	j.Attempt++
	j.Due = time.Now().Add(backoff(j.Attempt))
	heap.Push(&q.due, j) // waits here until it is due
}"""


def retry(root, length=0):
    s = Session(root, "orchard", "Retry queue drops jobs after a restart", "claude-opus-5-6", 0, length)
    s.ask("Jobs that were waiting for a retry disappear when the worker restarts. Find out why and fix it.")
    s.step("I'll start with how a retry is scheduled and what survives a restart.", [
        call("Grep", {"pattern": "backoff|Attempt", "path": "worker"}, 1, "worker/queue.go:41\nworker/queue.go:58\nworker/store.go:12"),
        read("worker/queue.go", QUEUE), read("worker/store.go", "type record struct {\n\tID      string\n\tPayload []byte\n\tDone    bool\n}")])
    s.step("The delay lives in an in-memory heap, and the store never hears about it. A test that restarts the queue between the failure and the retry should show it.", [
        call("Write", {"file_path": f"{HOME}orchard/worker/restart_test.go", "content": "func TestRetrySurvivesRestart(t *testing.T) {\n\ts := NewMemStore()\n\tq := New(s)\n\tq.Fail(Job{ID: \"a\"}, errBoom)\n\n\tq = New(s) // the restart\n\tif got := q.Waiting(); got != 1 {\n\t\tt.Fatalf(\"waiting = %d, want 1\", got)\n\t}\n}\n"}, 1),
        bash("go test ./worker -run TestRetrySurvivesRestart", 14, "--- FAIL: TestRetrySurvivesRestart (0.00s)\n    restart_test.go:9: waiting = 0, want 1\nFAIL", True)])
    s.step_in("Old workers must still be able to read the stored jobs. We deploy one machine at a time.")
    s.step("That is the bug, reproduced. Storing the due time with the job fixes it, and the heap can be rebuilt from the store when the worker starts.", [
        edit("worker/store.go", "type record struct {\n\tID      string\n\tPayload []byte\n\tDone    bool\n}", "type record struct {\n\tID          string\n\tPayload     []byte\n\tDone        bool\n\tNextAttempt time.Time // zero when the job is not waiting\n}"),
        edit("worker/queue.go", "func New(s Store) *Queue {\n\treturn &Queue{store: s}\n}", "func New(s Store) *Queue {\n\tq := &Queue{store: s}\n\tfor _, r := range s.Waiting() {\n\t\theap.Push(&q.due, r)\n\t}\n\treturn q\n}"),
        bash("go test ./...", 21, "ok  \torchard/worker\t0.412s\nok  \torchard/api\t1.108s")], 2400)
    s.agent("explore1", "Find everything that reads the stored record", [("Three readers.", [bash("grep -rn 'record{' --include=*.go .", 1, "worker/store.go:12\napi/jobs.go:88\ncmd/dump/main.go:31")])])
    s.agent("review1", "Look for other state that is lost on a restart", [("The rate limiter starts empty, which is harmless.", [bash("grep -rn 'sync.Map\\|map\\[' worker", 1, "worker/limit.go:19")])])
    s.step("Green. Before I call it done, one helper checks who else reads the stored record and another looks for the same mistake elsewhere.", [
        call("Agent", {"subagent_type": "Explore", "description": "find readers of the stored record", "prompt": "Find everything that reads the stored record"}, 48, "Three readers, none of them breaks on a new field.",
             toolUseResult={"agentId": "explore1", "agentType": "Explore", "status": "completed", "totalToolUseCount": 6, "totalDurationMs": 48000}),
        call("Agent", {"subagent_type": "Review", "description": "look for other state lost on restart", "prompt": "Look for other state that is lost on a restart"}, 61, "Only the rate limiter, and that one is harmless.",
             toolUseResult={"agentId": "review1", "agentType": "Review", "status": "completed", "totalToolUseCount": 9, "totalDurationMs": 61000})])
    s.step("Fixed: a job waiting for a retry now survives a restart.\n\n- **Cause.** The due time was only in memory. A restart rebuilt the queue from the store, and the store did not know the job was waiting.\n- **Fix.** The due time is stored with the job, and the queue is rebuilt from it.\n- **Checked.** A test restarts the queue in the middle of a wait. It failed before and passes now, with the rest of the suite.\n\nJobs that were already lost are not brought back by this.", out=700)
    s.tick(96)
    s.ask("Good. Do the jobs we already lost come back?")
    s.step("Not by themselves, but the payloads are still in the store. I'll count them first.", [
        bash("go run ./cmd/dump --undone --older-than 24h | wc -l", 6, "37")])
    s.step("There are 37. A one-off command can put them back in the queue, spread out so that they do not all run at once.", [
        call("Write", {"file_path": f"{HOME}orchard/cmd/requeue/main.go", "content": "package main\n\n// requeue puts jobs that were lost before the fix back in the queue.\n"}, 1),
        bash("go run ./cmd/requeue --dry-run", 9, "would requeue 37 jobs over 10m0s")])
    if s.at > NOW:  # now that its length is known, tell it again so that it ends now
        return retry(root, (s.at - NOW).seconds)
    s.save()


# workspace, title, model, minutes ago, then the turns: what was asked and
# the work as letters (r read, x ran, e edited, s only said, q asks and waits).
OPUS, SONNET, HAIKU = "claude-opus-5-6", "claude-sonnet-5-6", "claude-haiku-5-5"
OTHERS = [
    ("orchard", "Split the admin export into pages", SONNET, 46, [("The admin export times out on big accounts. Page it.", "rrrxreexx"), ("Keep the old link working.", "reex"), ("Ship it.", "xxs")]),
    ("fieldnotes", "Offline drafts lose their photos", OPUS, 95, [("Drafts written offline come back without photos. Why?", "rrrrrrxrrxxrxrreeexeexxxeeq")]),
    ("fieldnotes", "Move image resizing off the main thread", SONNET, 159, [("Scrolling stutters while images load.", "xrrxrreeexxeex"), ("Does it hold on an old phone?", "xxxxxs")]),
    ("tidewater-site", "Landing page copy, second pass", HAIKU, 214, [("Make the first paragraph say what it does.", "res"), ("Shorter.", "es"), ("And in Dutch.", "es")]),
    ("orchard", "Upgrade the job store to Postgres 17", OPUS, 1319, [("Plan and do the Postgres 17 upgrade for staging.", "rrrrsrrxxxxxeexxxxexxxxeexxxxxxxxs")]),
    ("kiosk-firmware", "Card reader hangs after sleep", OPUS, 1489, [("The reader stops answering after the kiosk sleeps.", "rrrrrrrrrrrrxxrrrrrxxxrrrreexxeexxxx"), ("Can we prove it on the bench?", "xxxxxxexxxxexs")]),
    ("fieldnotes", "Search ranks titles above body text", SONNET, 1609, [("Titles should win over body matches.", "rreex"), ("Exact words first.", "reexx"), ("Add the test we just did by hand.", "eexs")]),
    ("tidewater-site", "Fix the broken sitemap", HAIKU, 2899, [("The sitemap 404s.", "rxexs")]),
    ("orchard", "Explain the lease protocol", SONNET, 3049, [("How do leases work here? I need to explain it to a colleague.", "rrrrrrs"), ("Draw it.", "rs")]),
    ("kiosk-firmware", "Watchdog resets during updates", OPUS, 4399, [("The watchdog fires in the middle of an update.", "rrrxrrrrxxrreeexxxxeexxx"), ("It still happens on the slow boards.", "xxrrrxxeeexxxxxx"), ("Write down what we learned.", "rees")]),
    ("dotfiles", "Faster shell start", HAIKU, 4699, [("My shell takes a second to start.", "rxrxeexs")]),
]


def other(root, workspace, title, model, ago, turns):
    s = Session(root, workspace, title, model, ago, sum(len(w) for _, w in turns) * 22)
    for i, (text, work) in enumerate(turns):
        s.ask(text)
        for n, act in enumerate(work):
            path = f"{HOME}{workspace}/src/part{n % 5}.go"
            s.step("Next." if act != "s" else "Done, and checked.", {
                "r": [call("Read", {"file_path": path}, 2)], "x": [call("Bash", {"command": "make test"}, 20)],
                "e": [call("Edit", {"file_path": path, "old_string": "a", "new_string": "b"}, 3)], "s": [],
                "q": [call("AskUserQuestion", {"questions": [{"question": "Keep the photos of deleted drafts for a week?"}]}, 0, None)]}[act])
        if i < len(turns) - 1:
            s.tick(40)
    s.save()


if __name__ == "__main__":
    retry(sys.argv[1])
    for row in OTHERS:
        other(sys.argv[1], *row)
    data = os.path.join(sys.argv[2], "cctrace")
    os.makedirs(os.path.join(data, "instances"), exist_ok=True)
    with open(os.path.join(data, "accounts.json"), "w") as f:
        json.dump({key: {"email": email, "plan": plan, "at": 1} for key, email, plan in (SAM, KIOSK)}, f)
    for sid, key in RUNS.items():
        with open(os.path.join(data, "instances", sid + ".json"), "w") as f:
            json.dump({"sessionId": sid, "account": key}, f)
