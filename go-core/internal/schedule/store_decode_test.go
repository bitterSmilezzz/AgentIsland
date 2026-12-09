package schedule

import (
	"encoding/json"
	"strings"
	"testing"
)

// decodeStore is the store's whole contract on the read side, and its field
// rules were only exercised through a file: a bad schema and broken JSON. Every
// range check below is what stops a hand-edited store from becoming a task that
// runs at the wrong time or never runs again, so each one gets its own case.
//
// These run on synthetic bytes — no file, no lock, no temp directory — because
// the rule under test is the rule, not the IO that carries it.

func decodeString(t *testing.T, body string) error {
	t.Helper()
	_, err := decodeStore([]byte(body))
	return err
}

func TestDecodeRejectsAFieldTheStoreCannotInterpret(t *testing.T) {
	base := func(task string) string {
		return `{"schema":1,"tasks":[` + task + `]}`
	}
	cases := []struct {
		name string
		body string
		want string
	}{
		{"broken json", `{`, "not valid json"},
		{"root is not an object", `[]`, "root must be an object"},
		{"schema missing", `{"tasks":[]}`, "schema must be an unsigned integer"},
		{"schema is a string", `{"schema":"1","tasks":[]}`, "schema must be an unsigned integer"},
		{"schema is unknown", `{"schema":2,"tasks":[]}`, "schema 2 is not supported"},
		{"tasks missing", `{"schema":1}`, "tasks must be an array"},
		{"task is not an object", base(`7`), "task must be an object"},
		{"task id missing", base(`{"spec":{"kind":"hourly","minute":0},"overlap":"skip"}`), "task.id must be a string"},
		{"task id empty", base(`{"id":"","spec":{"kind":"hourly","minute":0},"overlap":"skip"}`), "task.id length is out of range"},
		{"task id too long", base(`{"id":"` + strings.Repeat("a", 129) + `","spec":{"kind":"hourly","minute":0},"overlap":"skip"}`), "task.id length is out of range"},
		{"spec missing", base(`{"id":"job","overlap":"skip"}`), "task.spec is missing"},
		{"spec is not an object", base(`{"id":"job","spec":"hourly","overlap":"skip"}`), "spec must be an object"},
		{"spec kind missing", base(`{"id":"job","spec":{"minute":0},"overlap":"skip"}`), "spec.kind must be a string"},
		{"spec kind unknown", base(`{"id":"job","spec":{"kind":"yearly"},"overlap":"skip"}`), "unknown spec kind"},
		{"once target missing", base(`{"id":"job","spec":{"kind":"once"},"overlap":"skip"}`), "once.target_ms must be an integer"},
		{"hourly minute missing", base(`{"id":"job","spec":{"kind":"hourly"},"overlap":"skip"}`), "spec field must be an unsigned integer"},
		{"hourly minute negative", base(`{"id":"job","spec":{"kind":"hourly","minute":-1},"overlap":"skip"}`), "spec field must be an unsigned integer"},
		{"hourly minute over 255", base(`{"id":"job","spec":{"kind":"hourly","minute":256},"overlap":"skip"}`), "hourly.minute is out of range"},
		{"hourly minute 60", base(`{"id":"job","spec":{"kind":"hourly","minute":60},"overlap":"skip"}`), "hourly.minute is out of range"},
		{"daily hour 24", base(`{"id":"job","spec":{"kind":"daily","hour":24,"minute":0},"overlap":"skip"}`), "daily clock is out of range"},
		{"daily minute 60", base(`{"id":"job","spec":{"kind":"daily","hour":0,"minute":60},"overlap":"skip"}`), "daily clock is out of range"},
		{"weekly weekday 0", base(`{"id":"job","spec":{"kind":"weekly","weekday":0,"hour":0,"minute":0},"overlap":"skip"}`), "weekly clock is out of range"},
		{"weekly weekday 8", base(`{"id":"job","spec":{"kind":"weekly","weekday":8,"hour":0,"minute":0},"overlap":"skip"}`), "weekly clock is out of range"},
		{"overlap missing", base(`{"id":"job","spec":{"kind":"hourly","minute":0}}`), "task.overlap is missing"},
		{"overlap unknown", base(`{"id":"job","spec":{"kind":"hourly","minute":0},"overlap":"merge"}`), "unknown overlap policy"},
		{"state unknown", base(`{"id":"job","spec":{"kind":"hourly","minute":0},"overlap":"skip","state":"paused2"}`), "unknown task state"},
		{"run id without is_running", base(`{"id":"job","spec":{"kind":"hourly","minute":0},"overlap":"skip","run_id":"0f0e0d0c0b0a09080706050403020100"}`), "invalid active run id"},
		{"run id malformed", base(`{"id":"job","spec":{"kind":"hourly","minute":0},"overlap":"skip","is_running":true,"run_id":"not-a-run"}`), "invalid active run id"},
		{"retry count of 2", base(`{"id":"job","spec":{"kind":"hourly","minute":0},"overlap":"skip","retries_left":2}`), "invalid retry count"},
		{"counter negative", base(`{"id":"job","spec":{"kind":"hourly","minute":0},"overlap":"skip","fire_count":-1}`), "task counter must be an unsigned integer"},
		{"queued over the limit", base(`{"id":"job","spec":{"kind":"hourly","minute":0},"overlap":"skip","queued_overlaps":6}`), "queued_overlaps exceeds the queue limit"},
		{"budget limit is a string", base(`{"id":"job","spec":{"kind":"hourly","minute":0},"overlap":"skip","budget_limit":"10"}`), "budget_limit must be an integer or null"},
		{"duplicate task id", `{"schema":1,"tasks":[{"id":"job","spec":{"kind":"hourly","minute":0},"overlap":"skip"},{"id":"job","spec":{"kind":"daily","hour":3,"minute":0},"overlap":"skip"}]}`, "duplicate task id"},
		{"last tick is a string", `{"schema":1,"last_tick_ms":"now","tasks":[]}`, "last_tick_ms must be an integer or null"},
		{"lone surrogate", `{"schema":1,"tasks":[{"id":"\ud800","spec":{"kind":"hourly","minute":0},"overlap":"skip"}]}`, "not valid json"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			err := decodeString(t, item.body)
			if err == nil {
				t.Fatalf("the store accepted %s", item.name)
			}
			if !strings.Contains(err.Error(), item.want) {
				t.Fatalf("refusal reason drifted: %v (want %q)", err, item.want)
			}
		})
	}
}

func TestDecodeKeepsTheDistinctionsTheStoreDepends(t *testing.T) {
	// Absent is not zero, and zero is not absent. The store reads counters that
	// are genuinely optional (an old file may not carry them) and genuinely
	// meaningful at zero (a task that has never fired). Collapsing the two would
	// make "never fired" indistinguishable from "no record".
	store, err := decodeStore([]byte(`{"schema":1,"tasks":[
		{"id":"bare","spec":{"kind":"hourly","minute":0},"overlap":"skip"},
		{"id":"counted","spec":{"kind":"daily","hour":3,"minute":4},"overlap":"queue","state":"budget_exhausted","fire_count":0,"budget_spent":7,"budget_limit":null},
		{"id":"capped","spec":{"kind":"weekly","weekday":7,"hour":23,"minute":59},"overlap":"replace","is_running":false,"queued_overlaps":0,"retries_left":0}
	],"last_tick_ms":null}`))
	if err != nil {
		t.Fatalf("a valid store was refused: %v", err)
	}
	if len(store.tasks) != 3 {
		t.Fatalf("tasks: %d", len(store.tasks))
	}
	if store.lastTick != nil {
		t.Fatal("an explicit null last tick must stay absent")
	}
	bare := store.tasks[0]
	// The defaults are the store's documented ones: active, one retry left, not
	// running, no queued overlap.
	if bare.state != stateActive || bare.retries != 1 || bare.isRunning || bare.queued != 0 {
		t.Fatalf("defaults drifted: %q retries=%d running=%v queued=%d", bare.state, bare.retries, bare.isRunning, bare.queued)
	}
	if bare.spec.kind != "hourly" || bare.spec.minute != 0 {
		t.Fatalf("spec: %#v", bare.spec)
	}
	counted := store.tasks[1]
	if counted.state != stateBudgetExhausted || counted.spent != 7 || counted.fireCount != 0 {
		t.Fatalf("counters drifted: %q spent=%d fired=%d", counted.state, counted.spent, counted.fireCount)
	}
	if counted.limit != nil {
		t.Fatal("an explicit null budget limit must stay absent")
	}
	capped := store.tasks[2]
	if capped.spec.weekday != 7 || capped.spec.hour != 23 || capped.spec.minute != 59 {
		t.Fatalf("boundary clock drifted: %#v", capped.spec)
	}
	if capped.retries != 0 {
		t.Fatalf("an explicit zero retry count must stay zero: %d", capped.retries)
	}
}

func TestDecodeRejectsControlCharactersAndLoneSurrogatesEverywhere(t *testing.T) {
	// The check is over the whole document, not just the fields the store
	// interprets: a lone surrogate inside an ignored field is still a document
	// that different JSON readers would disagree about.
	for name, body := range map[string]string{
		"lone high surrogate": `{"schema":1,"unused":"\ud800","tasks":[]}`,
		"lone low surrogate":  `{"schema":1,"unused":"\udc00","tasks":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := decodeString(t, body); err == nil || !strings.Contains(err.Error(), "not valid json") {
				t.Fatalf("a lone surrogate was accepted: %v", err)
			}
		})
	}
	// Invalid UTF-8 bytes are a different failure from a bad escape: encoding/json
	// rejects them too, but the store's own check is what makes the refusal
	// depend on the bytes rather than on the decoder's tolerance, which differs
	// between JSON readers. The case is here so the utf8.Valid line is not dead
	// weight covered only by coincidence.
	rawInvalid := []byte("{\"schema\":1,\"tasks\":[],\"note\":\"\xff\"}")
	if _, err := decodeStore(rawInvalid); err == nil || !strings.Contains(err.Error(), "not valid json") {
		t.Fatalf("invalid utf-8 was accepted: %v", err)
	}
	// A well-formed pair must still pass: this rule is about invalid escapes,
	// not about non-ASCII content.
	if err := decodeString(t, `{"schema":1,"tasks":[{"id":"\ud83d\ude00","spec":{"kind":"hourly","minute":0},"overlap":"skip"}]}`); err != nil {
		t.Fatalf("a valid surrogate pair was refused: %v", err)
	}
}

func TestEncodeAndDecodeAgreeOnEveryWireName(t *testing.T) {
	// The encoder writes wire names through stateWireNames and the decoder reads
	// them back through a separate switch. If the two ever disagree, a store the
	// product wrote would be one the product refuses to read — which is exactly
	// the failure the file-based cases cannot see, because they write the JSON by
	// hand instead of encoding it.
	for internal, wire := range stateWireNames {
		body := `{"schema":1,"tasks":[{"id":"job","spec":{"kind":"hourly","minute":0},"overlap":"skip","state":"` + wire + `"}]}`
		store, err := decodeStore([]byte(body))
		if err != nil {
			t.Fatalf("the encoder's own wire name %q was refused: %v", wire, err)
		}
		if store.tasks[0].state != internal {
			t.Fatalf("wire name %q came back as %q, want %q", wire, store.tasks[0].state, internal)
		}
		// And the encoder produces that wire name from the internal one.
		encoded, err := storedSchedule{tasks: []storedTask{{
			id: "job", spec: spec{kind: "hourly"}, overlap: "skip", state: internal, retries: 1,
		}}}.encode()
		if err != nil {
			t.Fatalf("encode %q: %v", internal, err)
		}
		var document struct {
			Tasks []struct {
				State string `json:"state"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal(encoded, &document); err != nil {
			t.Fatalf("encoded bytes do not decode: %v", err)
		}
		if document.Tasks[0].State != wire {
			t.Fatalf("encoded state %q, want %q", document.Tasks[0].State, wire)
		}
	}
}
