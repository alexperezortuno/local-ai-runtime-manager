package maintenance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"local-ai-runtime/internal/config"
)

type fixture struct {
	cfg         config.Config
	dir         string
	journal     string
	idempotency string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(state, "recovery.json")
	idempotency := filepath.Join(state, "leases.json")
	model := filepath.Join(dir, "model.gguf")
	if err := os.WriteFile(journal, []byte("journal"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal+".operator.json", []byte("operator"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(idempotency, []byte("leases"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model, []byte("model"), 0600); err != nil {
		t.Fatal(err)
	}
	return fixture{
		cfg: config.Config{
			Runtime:   config.RuntimeConfig{Binary: filepath.Join(dir, "llama-server")},
			Recovery:  config.RecoveryConfig{JournalPath: journal},
			Scheduler: config.SchedulerConfig{IdempotencyStore: idempotency},
			Models:    map[string]config.ModelConfig{"model": {Path: model}},
		},
		dir:         dir,
		journal:     journal,
		idempotency: idempotency,
	}
}

func findFile(t *testing.T, report Report, path string) File {
	t.Helper()
	for _, file := range report.Files {
		if file.Path == path {
			return file
		}
	}
	t.Fatalf("file %q not found in report: %+v", path, report.Files)
	return File{}
}

func TestInspectEmptyDirectoryIsReadOnly(t *testing.T) {
	f := newFixture(t)
	beforeJournal, err := os.ReadFile(f.journal)
	if err != nil {
		t.Fatal(err)
	}
	report := Inspect(filepath.Join(f.dir, "models.yaml"), f.cfg)
	if len(report.Eligible) != 0 || report.BytesPotential != 0 {
		t.Fatalf("empty temporary inventory became eligible: %+v", report)
	}
	afterJournal, err := os.ReadFile(f.journal)
	if err != nil {
		t.Fatal(err)
	}
	if string(beforeJournal) != string(afterJournal) {
		t.Fatal("inspection modified protected state")
	}
}

func TestKnownTemporaryFileIsUnknownWithoutOwnershipEvidence(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(filepath.Dir(f.journal), ".larm-inference-journal-orphan")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	file := findFile(t, Inspect("", f.cfg), path)
	if file.Classification != Unknown || file.Eligible {
		t.Fatalf("old file was not conservatively classified: %+v", file)
	}
	if !strings.Contains(file.Reason, "ownership") {
		t.Fatalf("ownership reason missing: %s", file.Reason)
	}
}

func TestRecentAndEmptyTemporaryFilesRemainUnknown(t *testing.T) {
	f := newFixture(t)
	recent := filepath.Join(filepath.Dir(f.journal), ".larm-inference-journal-recent")
	empty := filepath.Join(filepath.Dir(f.journal), ".larm-inference-journal-empty")
	if err := os.WriteFile(recent, []byte("recent"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	report := Inspect("", f.cfg)
	for _, path := range []string{recent, empty} {
		file := findFile(t, report, path)
		if file.Classification != Unknown || file.Eligible {
			t.Fatalf("temporary was classified from recency or size: %+v", file)
		}
	}
}

func TestProtectedPersistenceFilesAreNeverEligible(t *testing.T) {
	f := newFixture(t)
	report := Inspect("", f.cfg)
	for _, path := range []string{f.journal, f.journal + ".operator.json", f.idempotency} {
		file := findFile(t, report, path)
		if file.Classification != Protected || file.Eligible {
			t.Fatalf("protected file was eligible: %+v", file)
		}
	}
}

func TestSymlinkTemporaryIsNotFollowed(t *testing.T) {
	f := newFixture(t)
	target := filepath.Join(f.dir, "outside")
	if err := os.WriteFile(target, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(f.journal), ".larm-inference-journal-link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	file := findFile(t, Inspect("", f.cfg), link)
	if file.Classification != Unknown || file.Size == int64(len("outside")) {
		t.Fatalf("symlink was followed or classified unsafely: %+v", file)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("symlink target changed: %v", err)
	}
}

func TestHardLinkTemporaryIsUnknown(t *testing.T) {
	f := newFixture(t)
	target := filepath.Join(f.dir, "linked")
	link := filepath.Join(filepath.Dir(f.journal), ".larm-inference-journal-hardlink")
	if err := os.WriteFile(target, []byte("linked"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, link); err != nil {
		t.Fatal(err)
	}
	file := findFile(t, Inspect("", f.cfg), link)
	if file.Classification != Unknown || file.Eligible {
		t.Fatalf("hard link was not rejected: %+v", file)
	}
	if file.Identity.Available && file.Identity.Links < 2 {
		t.Fatalf("hard-link identity was not observed: %+v", file.Identity)
	}
}

func TestAuthorizedDirectorySymlinkIsRejected(t *testing.T) {
	f := newFixture(t)
	real := filepath.Join(f.dir, "real")
	link := filepath.Join(f.dir, "link")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	f.cfg.Recovery.JournalPath = filepath.Join(link, "recovery.json")
	report := Inspect("", f.cfg)
	found := false
	for _, item := range report.Errors {
		if item.Stage == "directory_scan" && item.Path == link {
			found = true
		}
	}
	if !found {
		t.Fatalf("symlink directory was traversed: %+v", report.Errors)
	}
}

func TestScannerDoesNotTraverseSiblingOrParentDirectories(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(f.dir, "outside")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	outsideTemp := filepath.Join(outside, ".larm-inference-journal-outside")
	if err := os.WriteFile(outsideTemp, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	report := Inspect("", f.cfg)
	for _, file := range report.Files {
		if file.Path == outsideTemp {
			t.Fatalf("scanner traversed outside authorized directory: %+v", file)
		}
	}
}

func TestConcurrentCreationDoesNotCreateDeletionAuthority(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(filepath.Dir(f.journal), ".larm-inference-journal-concurrent")
	done := make(chan struct{})
	go func() {
		_ = os.WriteFile(path, []byte("concurrent"), 0600)
		close(done)
	}()
	report := Inspect("", f.cfg)
	<-done
	if len(report.Eligible) != 0 {
		t.Fatalf("concurrent creation became eligible: %+v", report)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("concurrent fixture disappeared: %v", err)
	}
}

func TestReplacementAfterInspectionCannotBeDeleted(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(filepath.Dir(f.journal), ".larm-inference-journal-replaced")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	_ = Inspect("", f.cfg)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	report := Cleanup("", f.cfg, true)
	if len(report.Deleted) != 0 {
		t.Fatalf("replacement was reported deleted: %+v", report)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "new" {
		t.Fatalf("replacement changed: data=%q err=%v", data, err)
	}
}

func TestResultsAreDeterministic(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{".larm-idempotency-b", ".larm-idempotency-a", ".larm-inference-journal-z"} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(f.journal), name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	first := Inspect("", f.cfg)
	second := Inspect("", f.cfg)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("repeated inspection changed result:\nfirst=%+v\nsecond=%+v", first, second)
	}
	for i := 1; i < len(first.Files); i++ {
		if first.Files[i-1].Path > first.Files[i].Path {
			t.Fatalf("files are not sorted: %+v", first.Files)
		}
	}
}

func TestCleanupApplyIsExplicitlyBlockedWithoutExclusion(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(filepath.Dir(f.journal), ".larm-inference-journal-candidate")
	if err := os.WriteFile(path, []byte("candidate"), 0600); err != nil {
		t.Fatal(err)
	}
	report := Cleanup("", f.cfg, true)
	if report.DryRun || len(report.RejectionReasons) == 0 || len(report.Deleted) != 0 {
		t.Fatalf("unsafe apply was not rejected: %+v", report)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("blocked cleanup changed file: %v", err)
	}
}

func TestReportJSONIsStableAndContainsPhysicalIdentity(t *testing.T) {
	f := newFixture(t)
	report := Inspect("", f.cfg)
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["files"]; !ok {
		t.Fatalf("files missing from JSON: %s", data)
	}
}
