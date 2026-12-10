package cli_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/internal/cli"
)

type answerSummaryJSON struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Body           string   `json:"body"`
	RetrievalText  string   `json:"retrieval_text"`
	Tags           []string `json:"tags"`
	Author         string   `json:"author"`
	UpdatedAt      string   `json:"updated_at"`
	VerifiedCommit string   `json:"verified_commit"`
	SupersededBy   []string `json:"superseded_by"`
	Drift          string   `json:"drift"`
	StaleAt        string   `json:"stale_at"`
}

func answerSummaryIDs(answers []answerSummaryJSON) []string {
	out := make([]string, len(answers))
	for i, a := range answers {
		out[i] = a.ID
	}
	return out
}

func TestAnswerHookContract(t *testing.T) {
	dir := initRepo(t)
	head := commitFile(t, dir, "cache.go", "v1\n")
	question := "Which cache backend?"

	first := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json",
		"--label", "scope:durable", "--label", "header:Cache",
		"--branch", "main", "--path", "cache.go",
		"--body", "Redis\nOptions: Redis | Memcached", "--", question))
	if len(first.ID) != 40 || first.Title != question || first.Body != "Redis\nOptions: Redis | Memcached" {
		t.Fatalf("answer add ack = %+v, want a 40-char id, the question, and the body", first)
	}
	if !slices.Equal(first.Tags, []string{"header:Cache", "scope:durable"}) || first.VerifiedCommit != head {
		t.Fatalf("answer add ack tags/verified_commit = %v/%q, want both labels and %q", first.Tags, first.VerifiedCommit, head)
	}
	mustRun(t, dir, "answer", "add", "--json", "--label", "scope:ephemeral", "--body", "No", "--", "Run the slow suite?")
	second := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json",
		"--label", "scope:durable", "--body", "Memcached", "--", question))

	durable := mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "list", "--json", "--label", "scope:durable"))
	if len(durable) != 2 || !slices.Contains(answerSummaryIDs(durable), first.ID) || !slices.Contains(answerSummaryIDs(durable), second.ID) {
		t.Fatalf("durable list = %v, want exactly %s and %s", answerSummaryIDs(durable), first.ID, second.ID)
	}
	limited := mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "list", "--json", "--label", "scope:durable", "--limit", "1"))
	if !slices.Equal(answerSummaryIDs(limited), answerSummaryIDs(durable)[:1]) {
		t.Fatalf("--limit 1 = %v, want the head of the full list %v", answerSummaryIDs(limited), answerSummaryIDs(durable))
	}

	superseded := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "supersede", first.ID, "--by", second.ID, "--json"))
	if !slices.Equal(superseded.SupersededBy, []string{second.ID}) {
		t.Fatalf("supersede ack superseded_by = %v, want [%s]", superseded.SupersededBy, second.ID)
	}
	live := mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "list", "--json", "--label", "scope:durable"))
	if !slices.Equal(answerSummaryIDs(live), []string{second.ID}) {
		t.Fatalf("live durable list = %v, want only the replacement %s", answerSummaryIDs(live), second.ID)
	}
	all := mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "list", "--json", "--label", "scope:durable", "--include-superseded"))
	if len(all) != 2 {
		t.Fatalf("--include-superseded = %v, want both durable answers", answerSummaryIDs(all))
	}

	mustRun(t, dir, "answer", "supersede", first.ID, "--by", second.ID, "--clear")
	relevant := mustJSON[[]struct {
		Kind    string             `json:"kind"`
		Answer  *answerSummaryJSON `json:"answer"`
		Reasons []string           `json:"reasons"`
	}](t, mustRun(t, dir, "relevant", "cache.go", "--json"))
	if len(relevant) == 0 || relevant[0].Kind != "answer" || relevant[0].Answer == nil ||
		relevant[0].Answer.ID != first.ID || relevant[0].Answer.Body != first.Body || !slices.Contains(relevant[0].Reasons, "path") {
		t.Fatalf("relevant cache.go = %+v, want the path-anchored answer first with its body", relevant)
	}

	hits := mustJSON[[]struct {
		Kind   string             `json:"kind"`
		Answer *answerSummaryJSON `json:"answer"`
	}](t, mustRun(t, dir, "search", "memcached", "--json"))
	var found []string
	for _, h := range hits {
		if h.Kind == "answer" {
			found = append(found, h.Answer.ID)
		}
	}
	if !slices.Contains(found, second.ID) {
		t.Fatalf("search memcached answer hits = %v, want %s", found, second.ID)
	}

	shown := mustJSON[struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}](t, mustRun(t, dir, "show", second.ID, "--json"))
	if shown.Title != question || shown.Body != "Memcached" {
		t.Fatalf("show = %+v, want the question and Memcached", shown)
	}
}

func TestAnswerSupersedeBySelfIsUsage(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "a.go", "v1\n")
	add := []string{"answer", "add", "--json", "--label", "scope:durable", "--body", "Redis", "--", "Which cache?"}
	first := mustJSON[answerSummaryJSON](t, mustRun(t, dir, add...))
	again := mustJSON[answerSummaryJSON](t, mustRun(t, dir, add...))
	if again.ID != first.ID {
		t.Fatalf("identical answer add id = %s, want the reused %s", again.ID, first.ID)
	}
	_, _, err := runCLI(t, dir, "answer", "supersede", first.ID, "--by", again.ID, "--json")
	if cli.ExitCode(err) != 2 {
		t.Fatalf("answer supersede by itself err = %v (exit %d), want usage exit 2", err, cli.ExitCode(err))
	}
	live := mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "list", "--json"))
	if !slices.Equal(answerSummaryIDs(live), []string{first.ID}) {
		t.Fatalf("live answers = %v, want %s still listed", answerSummaryIDs(live), first.ID)
	}
}

func TestAnswerListCarriesExpiry(t *testing.T) {
	dir := initRepo(t)
	commitFile(t, dir, "a.go", "v1\n")
	fresh := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json", "--body", "Go", "--", "Which language?"))
	expired := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json", "--body", "Tabs", "--", "Indent style?"))
	mustRun(t, dir, "answer", "expire", expired.ID, "--json")
	stamps := map[string]string{}
	for _, a := range mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "list", "--json")) {
		stamps[a.ID] = a.StaleAt
	}
	if stamps[fresh.ID] != "" || stamps[expired.ID] == "" {
		t.Fatalf("list stale_at = %v, want empty for %s and set for the expired %s", stamps, fresh.ID, expired.ID)
	}
}

func TestAnswerFileModeCreate(t *testing.T) {
	dir := initRepo(t)
	path := strings.TrimSpace(mustRun(t, dir, "answer", "add", "--checkout", "--label", "scope:durable", "Deploy on Fridays?"))
	buf, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read buffer: %v", err)
	}
	if err := os.WriteFile(path, append(buf, []byte("No")...), 0o600); err != nil {
		t.Fatalf("write buffer: %v", err)
	}
	ack := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--apply", path, "--json"))
	if ack.Title != "Deploy on Fridays?" || ack.Body != "No" || !slices.Equal(ack.Tags, []string{"scope:durable"}) {
		t.Fatalf("file-mode answer = %+v, want the question, body No, and scope:durable", ack)
	}
}

func TestDocumentListLimitKeepsMostRecent(t *testing.T) {
	dir := initRepo(t)
	for _, title := range []string{"one", "two", "three"} {
		mustRun(t, dir, "note", "add", title)
	}
	full := mustJSON[[]struct {
		ID string `json:"id"`
	}](t, mustRun(t, dir, "note", "list", "--json"))
	limited := mustJSON[[]struct {
		ID string `json:"id"`
	}](t, mustRun(t, dir, "note", "list", "--json", "--limit", "2"))
	if len(full) != 3 || !slices.Equal(limited, full[:2]) {
		t.Fatalf("note list --limit 2 = %v, want the first two of %v", limited, full)
	}
}

// TestAnswerSearchRanksByWords pins answer search on words, not one phrase: the
// query's words come as several arguments, an answer holding them apart and
// joined by a hyphen is found, and one holding more of them ranks first.
func TestAnswerSearchRanksByWords(t *testing.T) {
	dir := initRepo(t)
	full := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json", "--body", "Yes",
		"--", "Does a spend-cap pause stop the run?"))
	partial := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json", "--body", "keep the spend cap",
		"--", "Which limit applies?"))
	mustRun(t, dir, "answer", "add", "--json", "--body", "No", "--", "Run the slow suite?")

	got := answerSummaryIDs(mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "search", "spend", "cap", "pause", "--json")))
	if want := []string{full.ID, partial.ID}; !slices.Equal(got, want) {
		t.Fatalf("answer search spend cap pause = %v, want %v (all three words, then two)", got, want)
	}
}

func TestAnswerSearchPhrase(t *testing.T) {
	dir := initRepo(t)
	titleHit := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json",
		"--body", "keep it running",
		"--", "Stop the and for daemon?"))
	bodyHit := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json",
		"--body", "restart com.yasyf.cc-unichat at /Users/yasyf/repos/cc-notes with the and for check",
		"--", "Daemon restart policy"))
	splitOnly := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json",
		"--body", "keep spend separate from cap",
		"--", "Limit policy"))
	contiguous := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json",
		"--body", "raise the spend cap",
		"--", "Budget policy"))

	got := answerSummaryIDs(mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "search", "--phrase", "  Spend Cap  ", "--json")))
	if want := []string{contiguous.ID}; !slices.Equal(got, want) {
		t.Fatalf("answer search --phrase spend cap = %v, want %v", got, want)
	}

	gotDefault := answerSummaryIDs(mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "search", "spend cap", "--json")))
	if len(gotDefault) != 2 || !slices.Contains(gotDefault, contiguous.ID) || !slices.Contains(gotDefault, splitOnly.ID) {
		t.Fatalf("answer search spend cap = %v, want both %s and %s", gotDefault, contiguous.ID, splitOnly.ID)
	}

	gotStop := answerSummaryIDs(mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "search", "--phrase", "the and for", "--json")))
	if want := []string{titleHit.ID, bodyHit.ID}; !slices.Equal(gotStop, want) {
		t.Fatalf("answer search --phrase stop words = %v, want %v", gotStop, want)
	}

	gotDotted := answerSummaryIDs(mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "search", "--phrase", "com.yasyf.cc-unichat", "--json")))
	if want := []string{bodyHit.ID}; !slices.Equal(gotDotted, want) {
		t.Fatalf("answer search --phrase dotted id = %v, want %v", gotDotted, want)
	}

	gotPath := answerSummaryIDs(mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "search", "--phrase", "/Users/yasyf/repos/cc-notes", "--json")))
	if want := []string{bodyHit.ID}; !slices.Equal(gotPath, want) {
		t.Fatalf("answer search --phrase path = %v, want %v", gotPath, want)
	}
}

func TestAnswerMatchJoinsItsWords(t *testing.T) {
	dir := initRepo(t)
	mustRun(t, dir, "answer", "add", "--json", "--body", "Yes", "--", "Does a spend-cap pause stop the run?")
	mustRun(t, dir, "answer", "add", "--json", "--body", "keep the spend cap", "--", "Which limit applies?")

	words := mustRun(t, dir, "answer", "match", "spend", "cap", "pause", "--json")
	if joined := mustRun(t, dir, "answer", "match", "spend cap pause", "--json"); words != joined {
		t.Fatalf("answer match spend cap pause = %s, want what answer match \"spend cap pause\" printed: %s", words, joined)
	}
	if strings.Contains(words, `"phrase"`) || strings.Contains(words, `"terms"`) {
		t.Fatalf("answer match JSON still includes dropped fields: %s", words)
	}
	if _, _, err := runCLI(t, dir, "answer", "match", "--nearest", "spend"); err == nil {
		t.Fatal("answer match --nearest succeeded, want unknown flag error")
	}
}

func TestAnswerRetrievalTextRoundTrip(t *testing.T) {
	dir := initRepo(t)
	type answerFullJSON struct {
		ID            string   `json:"id"`
		Title         string   `json:"title"`
		Body          string   `json:"body"`
		RetrievalText string   `json:"retrieval_text"`
		SupersededBy  []string `json:"superseded_by"`
	}

	first := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json",
		"--label", "scope:durable",
		"--body", "nonraise it by 2500",
		"--retrieval-text", "Spend cap: no, raise the spend cap by 2500.",
		"--", "2026-12-08, chat: nonraise it by 2500"))
	shown := mustJSON[answerFullJSON](t, mustRun(t, dir, "answer", "show", first.ID, "--json"))
	if shown.Body != "nonraise it by 2500" || shown.RetrievalText != "Spend cap: no, raise the spend cap by 2500." {
		t.Fatalf("answer show --json = %+v", shown)
	}
	plain := mustRun(t, dir, "answer", "show", first.ID)
	if !strings.Contains(plain, "nonraise it by 2500") || strings.Contains(plain, "Spend cap: no, raise the spend cap by 2500.") {
		t.Fatalf("plain answer show must display body, not retrieval_text:\n%s", plain)
	}

	mustRun(t, dir, "answer", "edit", first.ID, "--json", "--retrieval-text", "Spend cap: raise the spend cap by 2500 dollars.")
	edited := mustJSON[answerFullJSON](t, mustRun(t, dir, "answer", "show", first.ID, "--json"))
	if edited.Body != "nonraise it by 2500" || edited.RetrievalText != "Spend cap: raise the spend cap by 2500 dollars." {
		t.Fatalf("after edit answer show --json = %+v", edited)
	}

	fullList := mustJSON[[]answerFullJSON](t, mustRun(t, dir, "answer", "list", "--json", "--full"))
	if len(fullList) != 1 || fullList[0].RetrievalText != edited.RetrievalText {
		t.Fatalf("answer list --json --full = %+v", fullList)
	}

	second := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json",
		"--label", "scope:durable",
		"--body", "raise it by 5000",
		"--retrieval-text", "Spend cap: raise the spend cap by 5000 dollars.",
		"--", "2026-12-08, chat: raise it by 5000"))
	mustRun(t, dir, "answer", "supersede", first.ID, "--by", second.ID, "--json")

	superseded := mustJSON[answerFullJSON](t, mustRun(t, dir, "answer", "show", first.ID, "--json"))
	if superseded.RetrievalText != edited.RetrievalText || !slices.Equal(superseded.SupersededBy, []string{second.ID}) {
		t.Fatalf("after supersede answer show --json = %+v", superseded)
	}
}

func TestAnswerMatchJSONCarriesRetrievalText(t *testing.T) {
	dir := initRepo(t)
	withRT := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json",
		"--label", "scope:durable",
		"--body", "do hubrid dense + sparse",
		"--retrieval-text", "Retrieval method: use hybrid dense plus sparse retrieval.",
		"--", "2026-12-08, chat: do hubrid dense + sparse"))
	withoutRT := mustJSON[answerSummaryJSON](t, mustRun(t, dir, "answer", "add", "--json",
		"--label", "scope:durable",
		"--body", "keep hybrid index warm",
		"--", "Should the hybrid index stay warm?"))

	raw := mustRun(t, dir, "answer", "match", "hybrid", "--json", "--label", "scope:durable")
	matched := mustJSON[[]map[string]any](t, raw)
	byID := make(map[string]map[string]any, len(matched))
	for _, row := range matched {
		byID[row["id"].(string)] = row
	}
	if got := byID[withRT.ID]["retrieval_text"]; got != "Retrieval method: use hybrid dense plus sparse retrieval." {
		t.Fatalf("answer match --json with retrieval_text = %#v", byID[withRT.ID])
	}
	if _, ok := byID[withoutRT.ID]["retrieval_text"]; ok {
		t.Fatalf("answer match --json without retrieval_text unexpectedly included key: %#v", byID[withoutRT.ID])
	}

	listed := mustJSON[[]answerSummaryJSON](t, mustRun(t, dir, "answer", "list", "--json", "--label", "scope:durable"))
	listByID := make(map[string]answerSummaryJSON, len(listed))
	for _, row := range listed {
		listByID[row.ID] = row
	}
	if listByID[withRT.ID].RetrievalText != "Retrieval method: use hybrid dense plus sparse retrieval." || listByID[withoutRT.ID].RetrievalText != "" {
		t.Fatalf("answer list --json retrieval_text = %+v", listByID)
	}
}
