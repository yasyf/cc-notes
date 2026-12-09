package model

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// preAttachmentGoldens pins the exact v1 wire bytes of every op kind that
// existed before attachments, one single-op pack per kind. The bytes are part
// of the storage format — commit hashes and therefore entity ids derive from
// them — so any marshal-layout drift must fail here.
var preAttachmentGoldens = []struct {
	kind string
	op   Op
	want string
}{
	{"create_note", CreateNote{
		Nonce: testNonce, Title: "Deploy runbook", Body: "Ship from green main only.",
		Tags: []string{"ops", "ci"},
		Anchors: []Anchor{
			{Kind: AnchorCommit, Value: testID},
			{Kind: AnchorPath, Value: "docs/deploy.md"},
		},
	}, `{"v":1,"lamport":42,"ops":[{"kind":"create_note","nonce":"0123456789abcdef0123456789abcdef","title":"Deploy runbook","body":"Ship from green main only.","tags":["ops","ci"],"anchors":[{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"},{"kind":"path","value":"docs/deploy.md"}]}]}`},
	{
		"set_title",
		SetTitle{Title: "New title"},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_title","title":"New title"}]}`,
	},
	{
		"set_body",
		SetBody{Body: "New body"},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_body","body":"New body"}]}`,
	},
	{
		"set_when",
		SetWhen{When: "before touching the auth flow"},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_when","when":"before touching the auth flow"}]}`,
	},
	{
		"add_tag",
		AddTag{Tag: "urgent"},
		`{"v":1,"lamport":42,"ops":[{"kind":"add_tag","tag":"urgent"}]}`,
	},
	{
		"remove_tag",
		RemoveTag{Tag: "stale"},
		`{"v":1,"lamport":42,"ops":[{"kind":"remove_tag","tag":"stale"}]}`,
	},
	{
		"add_anchor",
		AddAnchor{Anchor: Anchor{Kind: AnchorPath, Value: "model/pack.go"}},
		`{"v":1,"lamport":42,"ops":[{"kind":"add_anchor","anchor":{"kind":"path","value":"model/pack.go"}}]}`,
	},
	{
		"remove_anchor",
		RemoveAnchor{Anchor: Anchor{Kind: AnchorBranch, Value: "main"}},
		`{"v":1,"lamport":42,"ops":[{"kind":"remove_anchor","anchor":{"kind":"branch","value":"main"}}]}`,
	},
	{
		"delete_note",
		DeleteNote{},
		`{"v":1,"lamport":42,"ops":[{"kind":"delete_note"}]}`,
	},
	{"verify_note", VerifyNote{
		Witness: []AnchorWitness{
			{Anchor: Anchor{Kind: AnchorPath, Value: "docs/deploy.md"}, OID: "f1e2d3c4b5a60718293a4b5c6d7e8f90a1b2c3d4"},
		},
		VerifiedCommit: testParent,
	}, `{"v":1,"lamport":42,"ops":[{"kind":"verify_note","witness":[{"anchor":{"kind":"path","value":"docs/deploy.md"},"oid":"f1e2d3c4b5a60718293a4b5c6d7e8f90a1b2c3d4"}],"verified_commit":"00112233445566778899aabbccddeeff00112233"}]}`},
	{
		"add_superseded_by",
		AddSupersededBy{ID: testID},
		`{"v":1,"lamport":42,"ops":[{"kind":"add_superseded_by","id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}]}`,
	},
	{
		"remove_superseded_by",
		RemoveSupersededBy{ID: testID},
		`{"v":1,"lamport":42,"ops":[{"kind":"remove_superseded_by","id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}]}`,
	},
	{
		"mark_stale",
		MarkStale{Reason: "broken in prod"},
		`{"v":1,"lamport":42,"ops":[{"kind":"mark_stale","reason":"broken in prod"}]}`,
	},
	{
		"clear_stale",
		ClearStale{},
		`{"v":1,"lamport":42,"ops":[{"kind":"clear_stale"}]}`,
	},
	// The anchored form this binary writes; the pre-anchor wire form is pinned
	// decode-side in TestPackGoldenBytesPreAnchorTaskDecodes.
	{"create_task", CreateTask{
		Nonce: testNonce, Title: "Fix flaky sync", Description: "Two-clone round-trip flakes",
		Type: TypeBug, Priority: 1, Branch: "feature/sync", Parent: testParent,
		Labels: []string{"ci", "sync"},
		Anchors: []Anchor{
			{Kind: AnchorPath, Value: "internal/sync/sync.go"},
			{Kind: AnchorDir, Value: "internal/sync"},
		},
	}, `{"v":1,"lamport":42,"ops":[{"kind":"create_task","nonce":"0123456789abcdef0123456789abcdef","title":"Fix flaky sync","description":"Two-clone round-trip flakes","type":"bug","priority":1,"branch":"feature/sync","parent":"00112233445566778899aabbccddeeff00112233","labels":["ci","sync"],"anchors":[{"kind":"path","value":"internal/sync/sync.go"},{"kind":"dir","value":"internal/sync"}]}]}`},
	{"create_sprint", CreateSprint{
		Nonce: testNonce, Title: "Q3 sync hardening", Description: "Stabilize two-clone sync",
		Project: testParent, Labels: []string{"ops", "sync"},
	}, `{"v":1,"lamport":42,"ops":[{"kind":"create_sprint","nonce":"0123456789abcdef0123456789abcdef","title":"Q3 sync hardening","description":"Stabilize two-clone sync","project":"00112233445566778899aabbccddeeff00112233","labels":["ops","sync"]}]}`},
	{"create_project", CreateProject{
		Nonce: testNonce, Title: "Platform", Description: "Core infrastructure", Labels: []string{"infra"},
	}, `{"v":1,"lamport":42,"ops":[{"kind":"create_project","nonce":"0123456789abcdef0123456789abcdef","title":"Platform","description":"Core infrastructure","labels":["infra"]}]}`},
	{"create_doc", CreateDoc{
		Nonce: testNonce, Title: "Auth architecture", Body: "How the token refresh loop works.",
		When: "before touching the auth flow", Tags: []string{"auth", "arch"},
		Anchors: []Anchor{{Kind: AnchorPath, Value: "internal/auth/token.go"}},
	}, `{"v":1,"lamport":42,"ops":[{"kind":"create_doc","nonce":"0123456789abcdef0123456789abcdef","title":"Auth architecture","body":"How the token refresh loop works.","when":"before touching the auth flow","tags":["auth","arch"],"anchors":[{"kind":"path","value":"internal/auth/token.go"}]}]}`},
	{"create_log", CreateLog{
		Nonce: testNonce, Title: "Auth rollout", Tags: []string{"ops", "auth"},
		Anchors: []Anchor{{Kind: AnchorDir, Value: "internal/auth"}},
	}, `{"v":1,"lamport":42,"ops":[{"kind":"create_log","nonce":"0123456789abcdef0123456789abcdef","title":"Auth rollout","tags":["ops","auth"],"anchors":[{"kind":"dir","value":"internal/auth"}]}]}`},
	{
		"append_entry",
		AppendEntry{Text: "flipped to 5%"},
		`{"v":1,"lamport":42,"ops":[{"kind":"append_entry","text":"flipped to 5%"}]}`,
	},
	{
		"set_description",
		SetDescription{Description: "Updated description"},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_description","description":"Updated description"}]}`,
	},
	{
		"set_type",
		SetType{Type: TypeEpic},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_type","type":"epic"}]}`,
	},
	{
		"set_priority",
		SetPriority{Priority: 3},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_priority","priority":3}]}`,
	},
	{
		"set_status",
		SetStatus{Status: StatusDone},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_status","status":"done"}]}`,
	},
	{
		"set_assignee",
		SetAssignee{Assignee: "agent-1"},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_assignee","assignee":"agent-1"}]}`,
	},
	{
		"claim",
		Claim{Assignee: "agent-2"},
		`{"v":1,"lamport":42,"ops":[{"kind":"claim","assignee":"agent-2"}]}`,
	},
	{
		"renew",
		Renew{},
		`{"v":1,"lamport":42,"ops":[{"kind":"renew"}]}`,
	},
	{
		"reclaim",
		Reclaim{Assignee: "agent-2", From: "agent-1", AfterLamport: 5},
		`{"v":1,"lamport":42,"ops":[{"kind":"reclaim","assignee":"agent-2","from":"agent-1","after_lamport":5}]}`,
	},
	{
		"add_label",
		AddLabel{Label: "backend"},
		`{"v":1,"lamport":42,"ops":[{"kind":"add_label","label":"backend"}]}`,
	},
	{
		"remove_label",
		RemoveLabel{Label: "frontend"},
		`{"v":1,"lamport":42,"ops":[{"kind":"remove_label","label":"frontend"}]}`,
	},
	{
		"add_dep",
		AddDep{ID: testID},
		`{"v":1,"lamport":42,"ops":[{"kind":"add_dep","id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}]}`,
	},
	{
		"remove_dep",
		RemoveDep{ID: testID},
		`{"v":1,"lamport":42,"ops":[{"kind":"remove_dep","id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}]}`,
	},
	{
		"link_commit",
		LinkCommit{SHA: testID},
		`{"v":1,"lamport":42,"ops":[{"kind":"link_commit","sha":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}]}`,
	},
	{
		"unlink_commit",
		UnlinkCommit{SHA: testParent},
		`{"v":1,"lamport":42,"ops":[{"kind":"unlink_commit","sha":"00112233445566778899aabbccddeeff00112233"}]}`,
	},
	{
		"set_parent",
		SetParent{Parent: testParent},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_parent","parent":"00112233445566778899aabbccddeeff00112233"}]}`,
	},
	{
		"add_comment",
		AddComment{Body: "Taking this one."},
		`{"v":1,"lamport":42,"ops":[{"kind":"add_comment","body":"Taking this one."}]}`,
	},
	{
		"set_branch",
		SetBranch{Branch: "feature/x"},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_branch","branch":"feature/x"}]}`,
	},
	{
		"set_sprint",
		SetSprint{Sprint: testID},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_sprint","sprint":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}]}`,
	},
	{
		"set_project",
		SetProject{Project: testParent},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_project","project":"00112233445566778899aabbccddeeff00112233"}]}`,
	},
	{
		"set_sprint_status",
		SetSprintStatus{Status: SprintActive},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_sprint_status","status":"active"}]}`,
	},
	{
		"set_project_status",
		SetProjectStatus{Status: ProjectArchived},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_project_status","status":"archived"}]}`,
	},
	{
		"set_start_date",
		SetStartDate{Date: 1700000000},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_start_date","date":1700000000}]}`,
	},
	{
		"set_end_date",
		SetEndDate{Date: 1701000000},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_end_date","date":1701000000}]}`,
	},
	{
		"add_criterion",
		AddCriterion{ID: "crit-1", Text: "all tests pass", Script: "go test ./..."},
		`{"v":1,"lamport":42,"ops":[{"kind":"add_criterion","id":"crit-1","text":"all tests pass","script":"go test ./..."}]}`,
	},
	{
		"remove_criterion",
		RemoveCriterion{ID: "crit-1"},
		`{"v":1,"lamport":42,"ops":[{"kind":"remove_criterion","id":"crit-1"}]}`,
	},
	{
		"set_criterion_text",
		SetCriterionText{ID: "crit-1", Text: "all tests pass under -race"},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_criterion_text","id":"crit-1","text":"all tests pass under -race"}]}`,
	},
	{
		"set_criterion_status",
		SetCriterionStatus{ID: "crit-1", Status: CriterionMet},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_criterion_status","id":"crit-1","status":"met"}]}`,
	},
	{
		"set_criterion_script",
		SetCriterionScript{ID: "crit-1", Script: "make check"},
		`{"v":1,"lamport":42,"ops":[{"kind":"set_criterion_script","id":"crit-1","script":"make check"}]}`,
	},
	{"checkpoint", Checkpoint{
		EntityID: testID,
		State: Note{
			ID: testID, Title: "Deploy runbook", Body: "Ship from green main only.",
			Tags: []string{"ops"}, Anchors: []Anchor{{Kind: AnchorCommit, Value: testID}},
			Author: "ada", CreatedAt: 100, UpdatedAt: 200,
			SupersededBy: []EntityID{}, Head: testParent,
		},
		CoversLamport: 5,
		CoversShas:    []SHA{testParent, testID},
	}, `{"v":1,"lamport":42,"ops":[{"kind":"checkpoint","entity_id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","state_kind":"note","state":{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Deploy runbook","body":"Ship from green main only.","tags":["ops"],"anchors":[{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}],"author":"ada","created_at":100,"updated_at":200,"deleted":false,"verified_at":0,"verified_by":"","verified_commit":"","witness":null,"superseded_by":[],"stale_at":0,"stale_by":"","stale_reason":"","head":"00112233445566778899aabbccddeeff00112233"},"covers_lamport":5,"covers_shas":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"]}]}`},
}

// preAttachmentKinds is the closed set of op kinds that predate attachments,
// pinned as literals so the golden table cannot silently shrink when the
// registry grows.
var preAttachmentKinds = []string{
	"create_note", "set_title", "set_body", "set_when", "add_tag", "remove_tag",
	"add_anchor", "remove_anchor", "delete_note", "verify_note",
	"add_superseded_by", "remove_superseded_by", "mark_stale", "clear_stale",
	"create_task", "create_sprint", "create_project", "create_doc", "create_log",
	"append_entry", "set_description", "set_type", "set_priority", "set_status",
	"set_assignee", "claim", "renew", "reclaim", "add_label", "remove_label",
	"add_dep", "remove_dep", "link_commit", "unlink_commit", "set_parent",
	"add_comment", "set_branch", "set_sprint", "set_project",
	"set_sprint_status", "set_project_status", "set_start_date", "set_end_date",
	"add_criterion", "remove_criterion", "set_criterion_text",
	"set_criterion_status", "set_criterion_script", "checkpoint",
}

// TestPackGoldenBytesEveryPreAttachmentKind asserts every pre-attachment op
// kind still marshals to its pinned wire bytes and decodes back from them:
// the attachment change must be byte-neutral for existing histories.
func TestPackGoldenBytesEveryPreAttachmentKind(t *testing.T) {
	covered := make(map[string]bool, len(preAttachmentGoldens))
	for _, tc := range preAttachmentGoldens {
		covered[tc.kind] = true
	}
	for _, kind := range preAttachmentKinds {
		if !covered[kind] {
			t.Errorf("pre-attachment kind %q missing from the golden table", kind)
		}
	}
	if got, want := len(preAttachmentGoldens), len(preAttachmentKinds); got != want {
		t.Errorf("golden table has %d rows, want %d", got, want)
	}

	for _, tc := range preAttachmentGoldens {
		t.Run(tc.kind, func(t *testing.T) {
			got, err := json.Marshal(Pack{Lamport: 42, Ops: []Op{tc.op}})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("marshal =\n%s\nwant\n%s", got, tc.want)
			}
			back, err := DecodePack([]byte(tc.want))
			if err != nil {
				t.Fatalf("decode golden: %v", err)
			}
			again, err := json.Marshal(back)
			if err != nil {
				t.Fatalf("re-marshal: %v", err)
			}
			if string(again) != tc.want {
				t.Fatalf("re-marshal =\n%s\nwant\n%s", again, tc.want)
			}
		})
	}
}

// TestPackGoldenBytesAllPreAttachmentKindsOnePack marshals one pack carrying
// every pre-attachment op in golden-table order and asserts the whole-pack
// bytes are exactly the concatenation of the per-kind pinned fragments: the
// pack envelope itself is byte-stable too.
func TestPackGoldenBytesAllPreAttachmentKindsOnePack(t *testing.T) {
	const prefix = `{"v":1,"lamport":42,"ops":[`
	const suffix = `]}`
	ops := make([]Op, len(preAttachmentGoldens))
	fragments := make([]string, len(preAttachmentGoldens))
	for i, tc := range preAttachmentGoldens {
		ops[i] = tc.op
		frag, ok := strings.CutPrefix(tc.want, prefix)
		if !ok {
			t.Fatalf("golden for %q lacks pack prefix", tc.kind)
		}
		frag, ok = strings.CutSuffix(frag, suffix)
		if !ok {
			t.Fatalf("golden for %q lacks pack suffix", tc.kind)
		}
		fragments[i] = frag
	}
	want := prefix + strings.Join(fragments, ",") + suffix
	got, err := json.Marshal(Pack{Lamport: 42, Ops: ops})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != want {
		t.Fatalf("marshal =\n%s\nwant\n%s", got, want)
	}
}

// TestPackGoldenBytesAttachmentOps pins the exact v1 wire bytes of the two
// attachment op kinds, both directions: marshal to the pinned bytes and
// decode back to the identical op.
func TestPackGoldenBytesAttachmentOps(t *testing.T) {
	cases := []struct {
		kind string
		op   Op
		want string
	}{
		{
			"add_attachment",
			AddAttachment{Name: "trace.png", OID: testOID, Size: 2048},
			`{"v":1,"lamport":42,"ops":[{"kind":"add_attachment","name":"trace.png","oid":"e3b1c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","size":2048}]}`,
		},
		{
			"remove_attachment",
			RemoveAttachment{Name: "trace.png"},
			`{"v":1,"lamport":42,"ops":[{"kind":"remove_attachment","name":"trace.png"}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			pack := Pack{Lamport: 42, Ops: []Op{tc.op}}
			got, err := json.Marshal(pack)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("marshal =\n%s\nwant\n%s", got, tc.want)
			}
			back, err := DecodePack([]byte(tc.want))
			if err != nil {
				t.Fatalf("decode golden: %v", err)
			}
			if !reflect.DeepEqual(back, pack) {
				t.Fatalf("decode = %#v, want %#v", back, pack)
			}
		})
	}
}

// TestPackGoldenBytesRunbookOps pins the exact v1 wire bytes of every runbook
// op kind and a runbook checkpoint, both directions: marshal to the pinned
// bytes and decode back to the identical op. These bytes are storage format —
// entity ids derive from them — so any marshal-layout drift fails here.
func TestPackGoldenBytesRunbookOps(t *testing.T) {
	cases := []struct {
		kind string
		op   Op
		want string
	}{
		{
			// The anchored form this binary writes; the pre-anchor wire form is
			// pinned decode-side in TestPackGoldenBytesPreAnchorRunbookDecodes.
			"create_runbook",
			CreateRunbook{
				Nonce: testNonce, Title: "Deploy", Description: "ship", Labels: []string{"deploy", "ops"},
				Anchors: []Anchor{
					{Kind: AnchorPath, Value: "scripts/deploy.sh"},
					{Kind: AnchorBranch, Value: "main"},
				},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"create_runbook","nonce":"0123456789abcdef0123456789abcdef","title":"Deploy","description":"ship","labels":["deploy","ops"],"anchors":[{"kind":"path","value":"scripts/deploy.sh"},{"kind":"branch","value":"main"}]}]}`,
		},
		{
			// Anchor-less write form: the key stays present as [] (no omitempty).
			"create_runbook_anchorless",
			CreateRunbook{
				Nonce: testNonce, Title: "Deploy", Description: "ship", Labels: []string{"deploy", "ops"},
				Anchors: []Anchor{},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"create_runbook","nonce":"0123456789abcdef0123456789abcdef","title":"Deploy","description":"ship","labels":["deploy","ops"],"anchors":[]}]}`,
		},
		{
			"add_step",
			AddStep{ID: "s1", Text: "run tests", Command: "go test ./...", Position: "i"},
			`{"v":1,"lamport":42,"ops":[{"kind":"add_step","id":"s1","text":"run tests","command":"go test ./...","position":"i"}]}`,
		},
		{
			"remove_step",
			RemoveStep{ID: "s1"},
			`{"v":1,"lamport":42,"ops":[{"kind":"remove_step","id":"s1"}]}`,
		},
		{
			"set_step_text",
			SetStepText{ID: "s1", Text: "run tests under -race"},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_step_text","id":"s1","text":"run tests under -race"}]}`,
		},
		{
			"set_step_command",
			SetStepCommand{ID: "s1", Command: "go test -race ./..."},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_step_command","id":"s1","command":"go test -race ./..."}]}`,
		},
		{
			"set_step_position",
			SetStepPosition{ID: "s1", Position: "a"},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_step_position","id":"s1","position":"a"}]}`,
		},
		{
			"start_run",
			StartRun{ID: "r1", Task: testID},
			`{"v":1,"lamport":42,"ops":[{"kind":"start_run","id":"r1","task":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}]}`,
		},
		{
			"set_run_step_status",
			SetRunStepStatus{RunID: "r1", StepID: "s1", Status: StepDone, Note: "green"},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_run_step_status","run_id":"r1","step_id":"s1","status":"done","note":"green"}]}`,
		},
		{
			"finish_run",
			FinishRun{ID: "r1", Status: RunSucceeded},
			`{"v":1,"lamport":42,"ops":[{"kind":"finish_run","id":"r1","status":"succeeded"}]}`,
		},
		{
			"set_runbook_status",
			SetRunbookStatus{Status: RunbookArchived},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_runbook_status","status":"archived"}]}`,
		},
		{
			"checkpoint_runbook",
			Checkpoint{
				EntityID: testID,
				State: Runbook{
					ID: testID, Title: "Deploy", Description: "ship", Status: RunbookActive,
					Steps: []RunbookStep{{ID: "s1", Text: "test", Command: "go test", Position: "i"}},
					Runs: []RunbookRun{{
						ID: "r1", Task: testParent, Status: RunSucceeded,
						Runner: "ada", StartedAt: 200, FinishedAt: 300,
						Results: []RunbookStepResult{{StepID: "s1", Status: StepDone, Note: "ok", Actor: "ada", TS: 250}},
					}},
					Labels: []string{"ops"}, Comments: []Comment{{Author: "ada", TS: 100, Body: "init"}},
					Author: "ada", CreatedAt: 100, UpdatedAt: 300, ArchivedAt: 0, Head: testParent,
				},
				CoversLamport: 6,
				CoversShas:    []SHA{testParent, testID},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"checkpoint","entity_id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","state_kind":"runbook","state":{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Deploy","description":"ship","status":"active","steps":[{"id":"s1","text":"test","command":"go test","position":"i"}],"runs":[{"id":"r1","task":"00112233445566778899aabbccddeeff00112233","status":"succeeded","runner":"ada","started_at":200,"finished_at":300,"results":[{"step_id":"s1","status":"done","note":"ok","actor":"ada","ts":250}]}],"labels":["ops"],"comments":[{"author":"ada","ts":100,"body":"init"}],"author":"ada","created_at":100,"updated_at":300,"archived_at":0,"head":"00112233445566778899aabbccddeeff00112233"},"covers_lamport":6,"covers_shas":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"]}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			pack := Pack{Lamport: 42, Ops: []Op{tc.op}}
			got, err := json.Marshal(pack)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("marshal =\n%s\nwant\n%s", got, tc.want)
			}
			back, err := DecodePack([]byte(tc.want))
			if err != nil {
				t.Fatalf("decode golden: %v", err)
			}
			if !reflect.DeepEqual(back, pack) {
				t.Fatalf("decode = %#v, want %#v", back, pack)
			}
		})
	}
}

// TestPackGoldenBytesInvestigationOps pins the exact v1 wire bytes of every
// investigation op kind and a checkpoint over an investigation, both
// directions: marshal to the pinned bytes and decode back to the identical op.
// These bytes are storage format — entity ids derive from them — so any
// marshal-layout drift fails here.
func TestPackGoldenBytesInvestigationOps(t *testing.T) {
	cases := []struct {
		kind string
		op   Op
		want string
	}{
		{
			"create_investigation",
			CreateInvestigation{
				Nonce: testNonce, Title: "TestPool deadlock on CI",
				Premise: "Hangs began after 3d55ae2e; suspect the pool rewrite.",
				Tags:    []string{"ci", "deadlock"},
				Anchors: []Anchor{{Kind: AnchorCommit, Value: testID}, {Kind: AnchorDir, Value: "internal/pool"}},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"create_investigation","nonce":"0123456789abcdef0123456789abcdef","title":"TestPool deadlock on CI","premise":"Hangs began after 3d55ae2e; suspect the pool rewrite.","tags":["ci","deadlock"],"anchors":[{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"},{"kind":"dir","value":"internal/pool"}]}]}`,
		},
		{
			// Minimal create: nil Tags and Anchors (neither omitempty) pin the null
			// side of the wire format. Adding omitempty to either — which would drop
			// the key and change every tag-less or anchor-less investigation's entity
			// id — fails here.
			"create_investigation_minimal",
			CreateInvestigation{
				Nonce: testNonce, Title: "TestPool deadlock", Premise: "suspect the pool rewrite",
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"create_investigation","nonce":"0123456789abcdef0123456789abcdef","title":"TestPool deadlock","premise":"suspect the pool rewrite","tags":null,"anchors":null}]}`,
		},
		{
			"set_investigation_status",
			SetInvestigationStatus{Status: InvestigationRootCaused},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_investigation_status","status":"root_caused"}]}`,
		},
		{
			"set_root_cause",
			SetRootCause{Text: "Unbuffered results chan leaks a blocked send."},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_root_cause","text":"Unbuffered results chan leaks a blocked send."}]}`,
		},
		{
			"add_finding",
			AddFinding{ID: "find-1", Text: "commit 3d55ae2e (pool rewrite)"},
			`{"v":1,"lamport":42,"ops":[{"kind":"add_finding","id":"find-1","text":"commit 3d55ae2e (pool rewrite)"}]}`,
		},
		{
			"remove_finding",
			RemoveFinding{ID: "find-1"},
			`{"v":1,"lamport":42,"ops":[{"kind":"remove_finding","id":"find-1"}]}`,
		},
		{
			"set_finding_text",
			SetFindingText{ID: "find-1", Text: "commit 3d55ae2e~4 (earlier)"},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_finding_text","id":"find-1","text":"commit 3d55ae2e~4 (earlier)"}]}`,
		},
		{
			"set_finding_status",
			SetFindingStatus{ID: "find-1", Status: FindingCleared, Note: "bisect reproduces earlier"},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_finding_status","id":"find-1","status":"cleared","note":"bisect reproduces earlier"}]}`,
		},
		{
			// Note-less form: Note marshals omitempty, so the note key is absent.
			"set_finding_status_noteless",
			SetFindingStatus{ID: "find-1", Status: FindingConfirmed},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_finding_status","id":"find-1","status":"confirmed"}]}`,
		},
		{
			"add_fix_commit",
			AddFixCommit{SHA: testID},
			`{"v":1,"lamport":42,"ops":[{"kind":"add_fix_commit","sha":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}]}`,
		},
		{
			"remove_fix_commit",
			RemoveFixCommit{SHA: testParent},
			`{"v":1,"lamport":42,"ops":[{"kind":"remove_fix_commit","sha":"00112233445566778899aabbccddeeff00112233"}]}`,
		},
		{
			"add_follow_up",
			AddFollowUp{ID: testID},
			`{"v":1,"lamport":42,"ops":[{"kind":"add_follow_up","id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}]}`,
		},
		{
			"remove_follow_up",
			RemoveFollowUp{ID: testParent},
			`{"v":1,"lamport":42,"ops":[{"kind":"remove_follow_up","id":"00112233445566778899aabbccddeeff00112233"}]}`,
		},
		{
			"checkpoint_investigation",
			Checkpoint{
				EntityID:      testID,
				State:         investigationGoldenSnap(),
				CoversLamport: 6,
				CoversShas:    []SHA{testParent, testID},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"checkpoint","entity_id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","state_kind":"investigation","state":` + investigationGoldenSnapJSON + `,"covers_lamport":6,"covers_shas":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"]}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			pack := Pack{Lamport: 42, Ops: []Op{tc.op}}
			got, err := json.Marshal(pack)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("marshal =\n%s\nwant\n%s", got, tc.want)
			}
			back, err := DecodePack([]byte(tc.want))
			if err != nil {
				t.Fatalf("decode golden: %v", err)
			}
			if !reflect.DeepEqual(back, pack) {
				t.Fatalf("decode = %#v, want %#v", back, pack)
			}
		})
	}
}

// investigationGoldenSnap is a fully-populated investigation snapshot: every
// field non-zero, including findings (both dispositions, one note-bearing),
// model-bearing timeline entries, the sorted follow-up/fix-commit/commit sets,
// and an attachment. TestSnapshotGoldenBytesInvestigation pins its bytes and
// TestPackGoldenBytesInvestigationOps embeds them as a checkpoint state.
func investigationGoldenSnap() Investigation {
	return Investigation{
		ID: testID, Title: "TestPool deadlock on CI", Premise: "Hangs began after 3d55ae2e; suspect the pool rewrite.",
		Body: "Unbuffered results chan; fixed by buffering.", Status: InvestigationConfirmed,
		RootCause: "Unbuffered results chan + early return on ctx cancel leaks a blocked send.",
		Findings: []Finding{
			{ID: "find-1", Text: "commit 3d55ae2e (pool rewrite)", Status: FindingCleared, Note: "bisect reproduces earlier"},
			{ID: "find-2", Text: "unbuffered chan", Status: FindingConfirmed},
		},
		Entries: []LogEntry{
			{Author: "ada", TS: 150, Text: "opened after CI hang", Model: "claude-opus-4-8"},
			{Author: "bob", TS: 250, Text: "bisect reproduces at 3d55ae2e~4"},
		},
		FollowUps:    []EntityID{testParent, testID},
		FixCommits:   []SHA{testID},
		Commits:      []SHA{testParent},
		Tags:         []string{"ci", "deadlock"},
		Anchors:      []Anchor{{Kind: AnchorCommit, Value: testID}, {Kind: AnchorDir, Value: "internal/pool"}},
		SupersededBy: []EntityID{testParent},
		Author:       "ada", CreatedAt: 100, UpdatedAt: 300, ClosedAt: 300, ClosedBy: "ada",
		Head:        testParent,
		Attachments: []Attachment{{Name: "stacks.txt", OID: testOID, Size: 4096}},
	}
}

const investigationGoldenSnapJSON = `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"TestPool deadlock on CI","premise":"Hangs began after 3d55ae2e; suspect the pool rewrite.","body":"Unbuffered results chan; fixed by buffering.","status":"confirmed","root_cause":"Unbuffered results chan + early return on ctx cancel leaks a blocked send.","findings":[{"id":"find-1","text":"commit 3d55ae2e (pool rewrite)","status":"cleared","note":"bisect reproduces earlier"},{"id":"find-2","text":"unbuffered chan","status":"confirmed"}],"entries":[{"author":"ada","ts":150,"text":"opened after CI hang","model":"claude-opus-4-8"},{"author":"bob","ts":250,"text":"bisect reproduces at 3d55ae2e~4"}],"follow_ups":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"],"fix_commits":["a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"],"commits":["00112233445566778899aabbccddeeff00112233"],"tags":["ci","deadlock"],"anchors":[{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"},{"kind":"dir","value":"internal/pool"}],"superseded_by":["00112233445566778899aabbccddeeff00112233"],"author":"ada","created_at":100,"updated_at":300,"closed_at":300,"closed_by":"ada","deleted":false,"head":"00112233445566778899aabbccddeeff00112233","attachments":[{"name":"stacks.txt","oid":"e3b1c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","size":4096}]}`

// TestSnapshotGoldenBytesInvestigation pins the exact json.Marshal bytes of a
// fully-populated investigation snapshot. Checkpoint State embeds these bytes
// verbatim, and checkpoint encode determinism across replicas is part of the
// storage format, so any marshal-layout drift on any field fails here.
func TestSnapshotGoldenBytesInvestigation(t *testing.T) {
	got, err := json.Marshal(investigationGoldenSnap())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != investigationGoldenSnapJSON {
		t.Fatalf("marshal =\n%s\nwant\n%s", got, investigationGoldenSnapJSON)
	}
}

// openInvestigationGoldenSnap is a freshly-opened investigation: status open, no
// findings, no timeline entries, empty sets, no attachments, and zeroed
// closed_at/closed_by — exactly what a fresh fold produces. The empty (non-nil)
// slices match sortedKeys/sortedAnchors output, and Attachments stays nil so its
// omitempty key is absent.
func openInvestigationGoldenSnap() Investigation {
	return Investigation{
		ID: testID, Title: "TestPool deadlock", Premise: "suspect the pool rewrite",
		Status:       InvestigationOpen,
		Findings:     []Finding{},
		Entries:      []LogEntry{},
		FollowUps:    []EntityID{},
		FixCommits:   []SHA{},
		Commits:      []SHA{},
		Tags:         []string{},
		Anchors:      []Anchor{},
		SupersededBy: []EntityID{},
		Author:       "ada", CreatedAt: 100, UpdatedAt: 100, Head: testParent,
	}
}

const openInvestigationGoldenSnapJSON = `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"TestPool deadlock","premise":"suspect the pool rewrite","body":"","status":"open","root_cause":"","findings":[],"entries":[],"follow_ups":[],"fix_commits":[],"commits":[],"tags":[],"anchors":[],"superseded_by":[],"author":"ada","created_at":100,"updated_at":100,"closed_at":0,"closed_by":"","deleted":false,"head":"00112233445566778899aabbccddeeff00112233"}`

// TestSnapshotGoldenBytesOpenInvestigation pins the exact json.Marshal bytes of a
// freshly-opened investigation snapshot: the empty side of every omitempty and
// slice-emission decision. A change to attachment-less or open-status omission —
// which would alter the checkpoint bytes and therefore entity ids — fails here,
// and the assertion that no "attachments" key appears keeps that field's
// omitempty honest.
func TestSnapshotGoldenBytesOpenInvestigation(t *testing.T) {
	got, err := json.Marshal(openInvestigationGoldenSnap())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != openInvestigationGoldenSnapJSON {
		t.Fatalf("marshal =\n%s\nwant\n%s", got, openInvestigationGoldenSnapJSON)
	}
	if strings.Contains(string(got), `"attachments"`) {
		t.Errorf("open investigation snapshot bytes contain \"attachments\" key")
	}
}

// TestPackGoldenBytesPreAnchorRunbookDecodes pins the pre-anchor create_runbook
// wire bytes — the form every runbook chain written before anchors carries —
// decode-side only: the bytes must decode to the anchor-less op unchanged.
// The anchored marshal form is pinned in TestPackGoldenBytesRunbookOps; these
// bytes are never edited, only preserved.
func TestPackGoldenBytesPreAnchorRunbookDecodes(t *testing.T) {
	wire := `{"v":1,"lamport":42,"ops":[{"kind":"create_runbook","nonce":"0123456789abcdef0123456789abcdef","title":"Deploy","description":"ship","labels":["deploy","ops"]}]}`
	want := Pack{Lamport: 42, Ops: []Op{
		CreateRunbook{Nonce: testNonce, Title: "Deploy", Description: "ship", Labels: []string{"deploy", "ops"}},
	}}
	back, err := DecodePack([]byte(wire))
	if err != nil {
		t.Fatalf("decode pre-anchor golden: %v", err)
	}
	if !reflect.DeepEqual(back, want) {
		t.Fatalf("decode = %#v, want %#v", back, want)
	}
}

// TestPackGoldenBytesPreAnchorTaskDecodes pins the pre-anchor create_task wire
// bytes — the form every task chain written before task anchors carries —
// decode-side only: the bytes must decode to the anchor-less op unchanged. The
// anchored marshal form is pinned in the pre-attachment golden table; these
// bytes are never edited, only preserved.
func TestPackGoldenBytesPreAnchorTaskDecodes(t *testing.T) {
	wire := `{"v":1,"lamport":42,"ops":[{"kind":"create_task","nonce":"0123456789abcdef0123456789abcdef","title":"Fix flaky sync","description":"Two-clone round-trip flakes","type":"bug","priority":1,"branch":"feature/sync","parent":"00112233445566778899aabbccddeeff00112233","labels":["ci","sync"]}]}`
	want := Pack{Lamport: 42, Ops: []Op{
		CreateTask{
			Nonce: testNonce, Title: "Fix flaky sync", Description: "Two-clone round-trip flakes",
			Type: TypeBug, Priority: 1, Branch: "feature/sync", Parent: testParent,
			Labels: []string{"ci", "sync"},
		},
	}}
	back, err := DecodePack([]byte(wire))
	if err != nil {
		t.Fatalf("decode pre-anchor golden: %v", err)
	}
	if !reflect.DeepEqual(back, want) {
		t.Fatalf("decode = %#v, want %#v", back, want)
	}
}

// TestSnapshotGoldenBytesAnchorlessTask pins the exact json.Marshal bytes of an
// anchor-less, plan-less task snapshot: Anchors and Plan marshal omitempty, so
// the bytes — which checkpoint State embeds verbatim — must stay byte-identical
// to the pre-anchor form and carry neither key.
func TestSnapshotGoldenBytesAnchorlessTask(t *testing.T) {
	snap := Task{
		ID: testID, Branch: "feature/sync", Title: "Fix flaky sync",
		Description: "Two-clone round-trip flakes", Type: TypeBug, Status: StatusDone,
		Priority: 1, Assignee: "agent-7", HeartbeatAt: 300, HeartbeatLamport: 4,
		Labels: []string{"ci"}, BlockedBy: []EntityID{testParent}, Parent: testParent,
		Comments:  []Comment{{Author: "ada", TS: 100, Body: "on it"}},
		CreatedAt: 100, UpdatedAt: 300, StartedAt: 150, ClosedAt: 300,
		Commits: []SHA{testParent}, Head: testParent,
		Criteria: []Criterion{{ID: "crit-1", Text: "all tests pass", Status: CriterionMet}},
	}
	want := `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","branch":"feature/sync","title":"Fix flaky sync","description":"Two-clone round-trip flakes","type":"bug","status":"done","priority":1,"assignee":"agent-7","heartbeat_at":300,"heartbeat_lamport":4,"labels":["ci"],"blocked_by":["00112233445566778899aabbccddeeff00112233"],"parent":"00112233445566778899aabbccddeeff00112233","comments":[{"author":"ada","ts":100,"body":"on it"}],"created_at":100,"updated_at":300,"started_at":150,"closed_at":300,"commits":["00112233445566778899aabbccddeeff00112233"],"head":"00112233445566778899aabbccddeeff00112233","sprint":"","project":"","criteria":[{"id":"crit-1","text":"all tests pass","script":"","status":"met"}]}`
	got, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != want {
		t.Fatalf("marshal =\n%s\nwant\n%s", got, want)
	}
	for _, key := range []string{`"anchors"`, `"plan"`} {
		if strings.Contains(string(got), key) {
			t.Errorf("anchor-less, plan-less task snapshot bytes contain %s", key)
		}
	}
}

// TestPackGoldenBytesCriterionNote pins the exact v1 wire bytes of
// set_criterion_status carrying a note, both directions. The note-less form
// stays pinned unchanged in the pre-attachment golden table: Note marshals
// omitempty, so its bytes never gained a note key.
func TestPackGoldenBytesCriterionNote(t *testing.T) {
	pack := Pack{Lamport: 42, Ops: []Op{
		SetCriterionStatus{ID: "crit-1", Status: CriterionFailed, Note: "go test failed on TestSync"},
	}}
	want := `{"v":1,"lamport":42,"ops":[{"kind":"set_criterion_status","id":"crit-1","status":"failed","note":"go test failed on TestSync"}]}`
	got, err := json.Marshal(pack)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != want {
		t.Fatalf("marshal =\n%s\nwant\n%s", got, want)
	}
	back, err := DecodePack([]byte(want))
	if err != nil {
		t.Fatalf("decode golden: %v", err)
	}
	if !reflect.DeepEqual(back, pack) {
		t.Fatalf("decode = %#v, want %#v", back, pack)
	}
}

// TestSnapshotGoldenBytesAnchorlessRunbook pins the exact json.Marshal bytes of
// an anchor-less, undeleted runbook snapshot: Anchors and Deleted marshal
// omitempty, so the bytes — which checkpoint State embeds verbatim — must stay
// byte-identical to the pre-anchor form and carry no anchors or deleted key.
func TestSnapshotGoldenBytesAnchorlessRunbook(t *testing.T) {
	snap := Runbook{
		ID: testID, Title: "Deploy", Description: "ship", Status: RunbookActive,
		Steps: []RunbookStep{{ID: "s1", Text: "test", Command: "go test", Position: "i"}},
		Runs: []RunbookRun{{
			ID: "r1", Task: testParent, Status: RunSucceeded,
			Runner: "ada", StartedAt: 200, FinishedAt: 300,
			Results: []RunbookStepResult{{StepID: "s1", Status: StepDone, Note: "ok", Actor: "ada", TS: 250}},
		}},
		Labels: []string{"ops"}, Comments: []Comment{{Author: "ada", TS: 100, Body: "init"}},
		Author: "ada", CreatedAt: 100, UpdatedAt: 300, ArchivedAt: 0, Head: testParent,
	}
	want := `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Deploy","description":"ship","status":"active","steps":[{"id":"s1","text":"test","command":"go test","position":"i"}],"runs":[{"id":"r1","task":"00112233445566778899aabbccddeeff00112233","status":"succeeded","runner":"ada","started_at":200,"finished_at":300,"results":[{"step_id":"s1","status":"done","note":"ok","actor":"ada","ts":250}]}],"labels":["ops"],"comments":[{"author":"ada","ts":100,"body":"init"}],"author":"ada","created_at":100,"updated_at":300,"archived_at":0,"head":"00112233445566778899aabbccddeeff00112233"}`
	got, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != want {
		t.Fatalf("marshal =\n%s\nwant\n%s", got, want)
	}
	for _, key := range []string{`"anchors"`, `"deleted"`} {
		if strings.Contains(string(got), key) {
			t.Errorf("anchor-less runbook snapshot bytes contain %s", key)
		}
	}
}

// TestSnapshotGoldenBytesAttachmentless pins the exact json.Marshal bytes of
// attachment-less Note, Doc, and Log snapshots. Checkpoint State embeds these
// bytes verbatim in the wire form, and checkpoint encode determinism across
// replicas is part of the storage format: an attachment-less snapshot written
// by this binary must be byte-identical to one written before attachments
// existed.
func TestSnapshotGoldenBytesAttachmentless(t *testing.T) {
	cases := []struct {
		name string
		snap Snapshot
		want string
	}{
		{
			name: "note",
			snap: Note{
				ID: testID, Title: "Deploy runbook", Body: "Ship from green main only.",
				Tags: []string{"ops"}, Anchors: []Anchor{{Kind: AnchorCommit, Value: testID}},
				Author: "ada <ada@example.com>", CreatedAt: 100, UpdatedAt: 200,
				VerifiedAt: 150, VerifiedBy: "bob", VerifiedCommit: testParent,
				Witness:      []AnchorWitness{{Anchor: Anchor{Kind: AnchorCommit, Value: testID}, OID: testID}},
				SupersededBy: []EntityID{}, StaleAt: 160, StaleBy: "carol", StaleReason: "drifted",
				Head: testParent,
			},
			want: `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Deploy runbook","body":"Ship from green main only.","tags":["ops"],"anchors":[{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}],"author":"ada \u003cada@example.com\u003e","created_at":100,"updated_at":200,"deleted":false,"verified_at":150,"verified_by":"bob","verified_commit":"00112233445566778899aabbccddeeff00112233","witness":[{"anchor":{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"},"oid":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}],"superseded_by":[],"stale_at":160,"stale_by":"carol","stale_reason":"drifted","head":"00112233445566778899aabbccddeeff00112233"}`,
		},
		{
			name: "doc",
			snap: Doc{
				ID: testID, Title: "Auth architecture", Body: "How the token refresh loop works.",
				When: "before touching the auth flow", Tags: []string{"auth"},
				Anchors: []Anchor{{Kind: AnchorPath, Value: "internal/auth/token.go"}},
				Author:  "ada", CreatedAt: 100, UpdatedAt: 200,
				SupersededBy: []EntityID{}, Head: testParent,
			},
			want: `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Auth architecture","body":"How the token refresh loop works.","when":"before touching the auth flow","tags":["auth"],"anchors":[{"kind":"path","value":"internal/auth/token.go"}],"author":"ada","created_at":100,"updated_at":200,"deleted":false,"verified_at":0,"verified_by":"","verified_commit":"","witness":null,"superseded_by":[],"stale_at":0,"stale_by":"","stale_reason":"","head":"00112233445566778899aabbccddeeff00112233"}`,
		},
		{
			name: "log",
			snap: Log{
				ID: testID, Title: "Auth rollout",
				Entries: []LogEntry{{Author: "ada", TS: 150, Text: "flipped to 5%"}},
				Tags:    []string{"ops"}, Anchors: []Anchor{{Kind: AnchorDir, Value: "internal/auth"}},
				Author: "ada", CreatedAt: 100, UpdatedAt: 150, Head: testParent,
			},
			want: `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Auth rollout","entries":[{"author":"ada","ts":150,"text":"flipped to 5%"}],"tags":["ops"],"anchors":[{"kind":"dir","value":"internal/auth"}],"author":"ada","created_at":100,"updated_at":150,"deleted":false,"head":"00112233445566778899aabbccddeeff00112233"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(tc.snap)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("marshal =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

// TestPackGoldenBytesCheckpointFullState pins the exact v1 wire bytes of a
// checkpoint over a fully-populated snapshot of every entity kind that had no
// maximally-set golden — doc, log, task, sprint, and project. Every field is
// non-zero, including the nested structures (doc verification/witness/supersede/
// stale/attachments, log entries and attachments, task criteria/lease/comments,
// sprint dates/comments, project comments), so a marshal-layout drift on any
// field fails here. These bytes are storage format: entity ids derive from
// them, so the byte-splicing codec that replaces marshalOp must reproduce them.
func TestPackGoldenBytesCheckpointFullState(t *testing.T) {
	cases := []struct {
		kind string
		op   Op
		want string
	}{
		{
			"checkpoint_doc",
			Checkpoint{
				EntityID: testID,
				State: Doc{
					ID: testID, Title: "Auth architecture", Body: "How the token refresh loop works.",
					When: "before touching the auth flow", Tags: []string{"arch", "auth"},
					Anchors: []Anchor{
						{Kind: AnchorCommit, Value: testID},
						{Kind: AnchorPath, Value: "internal/auth/token.go"},
						{Kind: AnchorDir, Value: "internal/auth"},
						{Kind: AnchorBranch, Value: "main"},
					},
					Author: "ada <ada@example.com>", CreatedAt: 100, UpdatedAt: 200,
					VerifiedAt: 150, VerifiedBy: "bob", VerifiedCommit: testParent,
					Witness: []AnchorWitness{
						{Anchor: Anchor{Kind: AnchorCommit, Value: testID}, OID: testID},
						{Anchor: Anchor{Kind: AnchorPath, Value: "internal/auth/token.go"}, OID: testParent},
					},
					SupersededBy: []EntityID{testParent}, StaleAt: 160, StaleBy: "carol", StaleReason: "drifted",
					Head: testParent,
					Attachments: []Attachment{
						{Name: "diagram.svg", OID: testOID, Size: 512},
						{Name: "trace.png", OID: testOID, Size: 2048},
					},
				},
				CoversLamport: 5,
				CoversShas:    []SHA{testParent, testID},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"checkpoint","entity_id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","state_kind":"doc","state":{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Auth architecture","body":"How the token refresh loop works.","when":"before touching the auth flow","tags":["arch","auth"],"anchors":[{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"},{"kind":"path","value":"internal/auth/token.go"},{"kind":"dir","value":"internal/auth"},{"kind":"branch","value":"main"}],"author":"ada \u003cada@example.com\u003e","created_at":100,"updated_at":200,"deleted":false,"verified_at":150,"verified_by":"bob","verified_commit":"00112233445566778899aabbccddeeff00112233","witness":[{"anchor":{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"},"oid":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"},{"anchor":{"kind":"path","value":"internal/auth/token.go"},"oid":"00112233445566778899aabbccddeeff00112233"}],"superseded_by":["00112233445566778899aabbccddeeff00112233"],"stale_at":160,"stale_by":"carol","stale_reason":"drifted","head":"00112233445566778899aabbccddeeff00112233","attachments":[{"name":"diagram.svg","oid":"e3b1c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","size":512},{"name":"trace.png","oid":"e3b1c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","size":2048}]},"covers_lamport":5,"covers_shas":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"]}]}`,
		},
		{
			"checkpoint_log",
			Checkpoint{
				EntityID: testID,
				State: Log{
					ID: testID, Title: "Auth rollout",
					Entries: []LogEntry{
						{Author: "ada", TS: 150, Text: "flipped to 5%"},
						{Author: "bob", TS: 250, Text: "flipped to 50%"},
					},
					Tags: []string{"auth", "ops"},
					Anchors: []Anchor{
						{Kind: AnchorCommit, Value: testID},
						{Kind: AnchorDir, Value: "internal/auth"},
					},
					Author: "ada", CreatedAt: 100, UpdatedAt: 250, Head: testParent,
					Attachments: []Attachment{{Name: "trace.png", OID: testOID, Size: 2048}},
				},
				CoversLamport: 5,
				CoversShas:    []SHA{testParent, testID},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"checkpoint","entity_id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","state_kind":"log","state":{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Auth rollout","entries":[{"author":"ada","ts":150,"text":"flipped to 5%"},{"author":"bob","ts":250,"text":"flipped to 50%"}],"tags":["auth","ops"],"anchors":[{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"},{"kind":"dir","value":"internal/auth"}],"author":"ada","created_at":100,"updated_at":250,"deleted":false,"head":"00112233445566778899aabbccddeeff00112233","attachments":[{"name":"trace.png","oid":"e3b1c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","size":2048}]},"covers_lamport":5,"covers_shas":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"]}]}`,
		},
		{
			"checkpoint_task",
			Checkpoint{
				EntityID: testID,
				State: Task{
					ID: testID, Branch: "feature/sync", Title: "Fix flaky sync",
					Description: "Two-clone round-trip flakes", Type: TypeBug, Status: StatusDone,
					Priority: 1, Assignee: "agent-7", HeartbeatAt: 300, HeartbeatLamport: 4,
					Labels: []string{"ci", "sync"}, BlockedBy: []EntityID{testParent}, Parent: testParent,
					Comments: []Comment{
						{Author: "agent-7", TS: 300, Body: "on it"},
						{Author: "ada", TS: 320, Body: "thanks"},
					},
					CreatedAt: 100, UpdatedAt: 320, StartedAt: 200, ClosedAt: 400,
					Commits: []SHA{testID}, Head: testParent, Sprint: testID, Project: testParent,
					Criteria: []Criterion{
						{ID: "crit-1", Text: "all tests pass", Script: "go test ./...", Status: CriterionMet},
						{ID: "crit-2", Text: "no data races", Script: "", Status: CriterionMet},
					},
				},
				CoversLamport: 7,
				CoversShas:    []SHA{testParent, testID},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"checkpoint","entity_id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","state_kind":"task","state":{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","branch":"feature/sync","title":"Fix flaky sync","description":"Two-clone round-trip flakes","type":"bug","status":"done","priority":1,"assignee":"agent-7","heartbeat_at":300,"heartbeat_lamport":4,"labels":["ci","sync"],"blocked_by":["00112233445566778899aabbccddeeff00112233"],"parent":"00112233445566778899aabbccddeeff00112233","comments":[{"author":"agent-7","ts":300,"body":"on it"},{"author":"ada","ts":320,"body":"thanks"}],"created_at":100,"updated_at":320,"started_at":200,"closed_at":400,"commits":["a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"],"head":"00112233445566778899aabbccddeeff00112233","sprint":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","project":"00112233445566778899aabbccddeeff00112233","criteria":[{"id":"crit-1","text":"all tests pass","script":"go test ./...","status":"met"},{"id":"crit-2","text":"no data races","script":"","status":"met"}]},"covers_lamport":7,"covers_shas":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"]}]}`,
		},
		{
			"checkpoint_sprint",
			Checkpoint{
				EntityID: testID,
				State: Sprint{
					ID: testID, Project: testParent, Title: "Q3 sync hardening",
					Description: "Stabilize two-clone sync", Status: SprintCompleted,
					StartDate: 1700000000, EndDate: 1701000000, Labels: []string{"ops", "sync"},
					Commits: []SHA{testID},
					Comments: []Comment{
						{Author: "ada", TS: 150, Body: "kickoff"},
						{Author: "bob", TS: 900, Body: "wrap-up"},
					},
					Author: "ada", CreatedAt: 100, UpdatedAt: 900, StartedAt: 120, ClosedAt: 950,
					Head: testParent,
				},
				CoversLamport: 7,
				CoversShas:    []SHA{testParent, testID},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"checkpoint","entity_id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","state_kind":"sprint","state":{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","project":"00112233445566778899aabbccddeeff00112233","title":"Q3 sync hardening","description":"Stabilize two-clone sync","status":"completed","start_date":1700000000,"end_date":1701000000,"labels":["ops","sync"],"commits":["a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"],"comments":[{"author":"ada","ts":150,"body":"kickoff"},{"author":"bob","ts":900,"body":"wrap-up"}],"author":"ada","created_at":100,"updated_at":900,"started_at":120,"closed_at":950,"head":"00112233445566778899aabbccddeeff00112233"},"covers_lamport":7,"covers_shas":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"]}]}`,
		},
		{
			"checkpoint_project",
			Checkpoint{
				EntityID: testID,
				State: Project{
					ID: testID, Title: "Platform", Description: "Core infrastructure",
					Status: ProjectCompleted, Labels: []string{"infra", "platform"},
					Commits: []SHA{testParent, testID},
					Comments: []Comment{
						{Author: "ada", TS: 100, Body: "init"},
						{Author: "carol", TS: 800, Body: "shipped"},
					},
					Author: "ada", CreatedAt: 100, UpdatedAt: 800, ClosedAt: 850, Head: testParent,
				},
				CoversLamport: 9,
				CoversShas:    []SHA{testParent, testID},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"checkpoint","entity_id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","state_kind":"project","state":{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Platform","description":"Core infrastructure","status":"completed","labels":["infra","platform"],"commits":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"],"comments":[{"author":"ada","ts":100,"body":"init"},{"author":"carol","ts":800,"body":"shipped"}],"author":"ada","created_at":100,"updated_at":800,"closed_at":850,"head":"00112233445566778899aabbccddeeff00112233"},"covers_lamport":9,"covers_shas":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"]}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			pack := Pack{Lamport: 42, Ops: []Op{tc.op}}
			got, err := json.Marshal(pack)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("marshal =\n%s\nwant\n%s", got, tc.want)
			}
			back, err := DecodePack([]byte(tc.want))
			if err != nil {
				t.Fatalf("decode golden: %v", err)
			}
			if !reflect.DeepEqual(back, pack) {
				t.Fatalf("decode = %#v, want %#v", back, pack)
			}
		})
	}
}

// TestPackGoldenBytesPlanOps pins the exact v1 wire bytes of every plan op kind
// and a checkpoint over a plan, both directions: marshal to the pinned bytes and
// decode back to the identical op. These bytes are storage format — entity ids
// derive from them — so any marshal-layout drift fails here.
func TestPackGoldenBytesPlanOps(t *testing.T) {
	cases := []struct {
		kind string
		op   Op
		want string
	}{
		{
			"create_plan",
			CreatePlan{
				Nonce: testNonce, Title: "Add the plan kind",
				Body:   "## Context\nA Claude Code plan is never durably recorded.",
				Status: PlanApproved, Labels: []string{"core", "model"},
				Anchors: []Anchor{{Kind: AnchorCommit, Value: testID}, {Kind: AnchorDir, Value: "internal/fold"}},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"create_plan","nonce":"0123456789abcdef0123456789abcdef","title":"Add the plan kind","body":"## Context\nA Claude Code plan is never durably recorded.","status":"approved","labels":["core","model"],"anchors":[{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"},{"kind":"dir","value":"internal/fold"}]}]}`,
		},
		{
			// Minimal create: nil Labels and Anchors (neither omitempty) pin the null
			// side of the wire format. Adding omitempty to either — which would drop
			// the key and change every label-less or anchor-less plan's entity id —
			// fails here.
			"create_plan_minimal",
			CreatePlan{Nonce: testNonce, Title: "Add the plan kind", Body: "ninth kind", Status: PlanDraft},
			`{"v":1,"lamport":42,"ops":[{"kind":"create_plan","nonce":"0123456789abcdef0123456789abcdef","title":"Add the plan kind","body":"ninth kind","status":"draft","labels":null,"anchors":null}]}`,
		},
		{
			"set_plan_status",
			SetPlanStatus{Status: PlanExecuting},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_plan_status","status":"executing"}]}`,
		},
		{
			"set_plan_outcome",
			SetPlanOutcome{Outcome: "Shipped in v0.51.0; liveTips collapsed onto model.Kinds()."},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_plan_outcome","outcome":"Shipped in v0.51.0; liveTips collapsed onto model.Kinds()."}]}`,
		},
		{
			"set_plan",
			SetPlan{Plan: testID},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_plan","plan":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"}]}`,
		},
		{
			"checkpoint_plan",
			Checkpoint{
				EntityID:      testID,
				State:         planGoldenSnap(),
				CoversLamport: 6,
				CoversShas:    []SHA{testParent, testID},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"checkpoint","entity_id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","state_kind":"plan","state":` + planGoldenSnapJSON + `,"covers_lamport":6,"covers_shas":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"]}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			pack := Pack{Lamport: 42, Ops: []Op{tc.op}}
			got, err := json.Marshal(pack)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("marshal =\n%s\nwant\n%s", got, tc.want)
			}
			back, err := DecodePack([]byte(tc.want))
			if err != nil {
				t.Fatalf("decode golden: %v", err)
			}
			if !reflect.DeepEqual(back, pack) {
				t.Fatalf("decode = %#v, want %#v", back, pack)
			}
		})
	}
}

// TestPackGoldenBytesAnswerOps pins the v1 wire bytes of the answer create op
// and of a checkpoint carrying an answer state. These bytes are storage format —
// entity ids derive from them — so any marshal-layout drift fails here.
func TestPackGoldenBytesAnswerOps(t *testing.T) {
	cases := []struct {
		kind string
		op   Op
		want string
	}{
		{
			"create_answer",
			CreateAnswer{
				Nonce: testNonce, Title: "Which cache backend?",
				Body: "Redis\nOptions: Redis | Memcached", Tags: []string{"header:Cache", "scope:durable"},
				Anchors: []Anchor{{Kind: AnchorPath, Value: "internal/cache/cache.go"}, {Kind: AnchorBranch, Value: "main"}},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"create_answer","nonce":"0123456789abcdef0123456789abcdef","title":"Which cache backend?","body":"Redis\nOptions: Redis | Memcached","tags":["header:Cache","scope:durable"],"anchors":[{"kind":"path","value":"internal/cache/cache.go"},{"kind":"branch","value":"main"}]}]}`,
		},
		{
			"create_answer_minimal",
			CreateAnswer{Nonce: testNonce, Title: "Which cache backend?", Body: "Redis"},
			`{"v":1,"lamport":42,"ops":[{"kind":"create_answer","nonce":"0123456789abcdef0123456789abcdef","title":"Which cache backend?","body":"Redis","tags":null,"anchors":null}]}`,
		},
		{
			"create_answer_retrieval_text",
			CreateAnswer{Nonce: testNonce, Title: "Which cache backend?", Body: "Redis", RetrievalText: "Cache backend choice: use Redis."},
			`{"v":1,"lamport":42,"ops":[{"kind":"create_answer","nonce":"0123456789abcdef0123456789abcdef","title":"Which cache backend?","body":"Redis","retrieval_text":"Cache backend choice: use Redis.","tags":null,"anchors":null}]}`,
		},
		{
			"set_body_retrieval_text_only",
			SetBody{Body: "Redis", KeepBody: true, RetrievalText: new("Cache backend choice: use Valkey.")},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_body","body":"Redis","keep_body":true,"retrieval_text":"Cache backend choice: use Valkey."}]}`,
		},
		{
			"set_body_with_retrieval_text",
			SetBody{Body: "Valkey", RetrievalText: new("Cache backend choice: use Valkey.")},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_body","body":"Valkey","retrieval_text":"Cache backend choice: use Valkey."}]}`,
		},
		{
			"set_body_clear_retrieval_text",
			SetBody{Body: "Redis", KeepBody: true, RetrievalText: new("")},
			`{"v":1,"lamport":42,"ops":[{"kind":"set_body","body":"Redis","keep_body":true,"retrieval_text":""}]}`,
		},
		{
			"checkpoint_answer",
			Checkpoint{
				EntityID:      testID,
				State:         answerGoldenSnap(),
				CoversLamport: 3,
				CoversShas:    []SHA{testParent, testID},
			},
			`{"v":1,"lamport":42,"ops":[{"kind":"checkpoint","entity_id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","state_kind":"answer","state":` + answerGoldenSnapJSON + `,"covers_lamport":3,"covers_shas":["00112233445566778899aabbccddeeff00112233","a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"]}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			pack := Pack{Lamport: 42, Ops: []Op{tc.op}}
			got, err := json.Marshal(pack)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("marshal =\n%s\nwant\n%s", got, tc.want)
			}
			back, err := DecodePack([]byte(tc.want))
			if err != nil {
				t.Fatalf("decode golden: %v", err)
			}
			if !reflect.DeepEqual(back, pack) {
				t.Fatalf("decode = %#v, want %#v", back, pack)
			}
		})
	}
}

// answerGoldenSnap is a verified, superseded answer snapshot whose bytes
// TestPackGoldenBytesAnswerOps pins as a checkpoint state.
func answerGoldenSnap() Answer {
	return Answer{
		ID: testID, Title: "Which cache backend?", Body: "Redis",
		Tags: []string{"scope:durable"}, Anchors: []Anchor{{Kind: AnchorBranch, Value: "main"}},
		Author: "ada", CreatedAt: 100, UpdatedAt: 200,
		VerifiedAt: 150, VerifiedBy: "ada", VerifiedCommit: testParent, Witness: []AnchorWitness{},
		SupersededBy: []EntityID{testParent}, Head: testParent,
	}
}

const answerGoldenSnapJSON = `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Which cache backend?","body":"Redis","tags":["scope:durable"],"anchors":[{"kind":"branch","value":"main"}],"author":"ada","created_at":100,"updated_at":200,"deleted":false,"verified_at":150,"verified_by":"ada","verified_commit":"00112233445566778899aabbccddeeff00112233","witness":[],"superseded_by":["00112233445566778899aabbccddeeff00112233"],"stale_at":0,"stale_by":"","stale_reason":"","head":"00112233445566778899aabbccddeeff00112233"}`

// planGoldenSnap is a fully-populated plan snapshot: every field non-zero,
// including a comment, the sorted anchor and supersede sets, both close stamps,
// and the outcome. TestSnapshotGoldenBytesPlan pins its bytes and
// TestPackGoldenBytesPlanOps embeds them as a checkpoint state.
func planGoldenSnap() Plan {
	return Plan{
		ID: testID, Title: "Add the plan kind",
		Body:   "## Context\nA Claude Code plan is never durably recorded.",
		Status: PlanDone, Outcome: "Shipped in v0.51.0; liveTips collapsed onto model.Kinds().",
		Labels:       []string{"core", "model"},
		Comments:     []Comment{{Author: "ada", TS: 150, Body: "approved as written"}},
		Anchors:      []Anchor{{Kind: AnchorCommit, Value: testID}, {Kind: AnchorDir, Value: "internal/fold"}},
		SupersededBy: []EntityID{testParent},
		Author:       "ada", CreatedAt: 100, UpdatedAt: 300, StartedAt: 200, ClosedAt: 300, ClosedBy: "ada",
		Head: testParent,
	}
}

const planGoldenSnapJSON = `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Add the plan kind","body":"## Context\nA Claude Code plan is never durably recorded.","status":"done","outcome":"Shipped in v0.51.0; liveTips collapsed onto model.Kinds().","labels":["core","model"],"comments":[{"author":"ada","ts":150,"body":"approved as written"}],"anchors":[{"kind":"commit","value":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"},{"kind":"dir","value":"internal/fold"}],"superseded_by":["00112233445566778899aabbccddeeff00112233"],"author":"ada","created_at":100,"updated_at":300,"started_at":200,"closed_at":300,"closed_by":"ada","head":"00112233445566778899aabbccddeeff00112233","deleted":false}`

// draftPlanGoldenSnapJSON is a freshly-created draft plan: the empty side of
// every slice and stamp, exactly what a fresh fold produces. The empty (non-nil)
// slices match sortedKeys/sortedAnchors output.
const draftPlanGoldenSnapJSON = `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","title":"Add the plan kind","body":"## Context\nninth entity kind","status":"draft","outcome":"","labels":[],"comments":[],"anchors":[],"superseded_by":[],"author":"ada","created_at":100,"updated_at":100,"started_at":0,"closed_at":0,"closed_by":"","head":"00112233445566778899aabbccddeeff00112233","deleted":false}`

// TestSnapshotGoldenBytesPlan pins the exact json.Marshal bytes of a plan
// snapshot at both ends of its lifecycle. Checkpoint State embeds these bytes
// verbatim, and checkpoint encode determinism across replicas is part of the
// storage format, so any marshal-layout drift on any field fails here. The plan
// snapshot has no omitempty field, so no key is ever absent — the draft case is
// what pins that.
func TestSnapshotGoldenBytesPlan(t *testing.T) {
	draft := Plan{
		ID: testID, Title: "Add the plan kind", Body: "## Context\nninth entity kind",
		Status: PlanDraft, Labels: []string{}, Comments: []Comment{},
		Anchors: []Anchor{}, SupersededBy: []EntityID{},
		Author: "ada", CreatedAt: 100, UpdatedAt: 100, Head: testParent,
	}
	cases := []struct {
		name string
		snap Plan
		want string
	}{
		{"done", planGoldenSnap(), planGoldenSnapJSON},
		{"draft", draft, draftPlanGoldenSnapJSON},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(tc.snap)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("marshal =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

// TestSnapshotGoldenBytesPlannedTask pins where Task.Plan lands in the task wire
// layout — between project and criteria — for a task that has one. The plan-less
// side is pinned by TestSnapshotGoldenBytesAnchorlessTask, whose bytes predate
// this field and must stay byte-identical: Plan marshals omitempty precisely so
// that every existing task checkpoint keeps its pre-plan bytes.
func TestSnapshotGoldenBytesPlannedTask(t *testing.T) {
	snap := Task{
		ID: testID, Branch: "feature/plan", Title: "Wire the plan CLI",
		Description: "plan add/approve/start", Type: TypeTask, Status: StatusInProgress,
		Priority: 1, Assignee: "agent-7", HeartbeatAt: 300, HeartbeatLamport: 4,
		Labels: []string{"cli"}, BlockedBy: []EntityID{}, Comments: []Comment{},
		CreatedAt: 100, UpdatedAt: 300, StartedAt: 200,
		Commits: []SHA{}, Head: testParent, Plan: testID, Criteria: []Criterion{},
	}
	want := `{"id":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","branch":"feature/plan","title":"Wire the plan CLI","description":"plan add/approve/start","type":"task","status":"in_progress","priority":1,"assignee":"agent-7","heartbeat_at":300,"heartbeat_lamport":4,"labels":["cli"],"blocked_by":[],"parent":"","comments":[],"created_at":100,"updated_at":300,"started_at":200,"closed_at":0,"commits":[],"head":"00112233445566778899aabbccddeeff00112233","sprint":"","project":"","plan":"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0","criteria":[]}`
	got, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != want {
		t.Fatalf("marshal =\n%s\nwant\n%s", got, want)
	}
}
