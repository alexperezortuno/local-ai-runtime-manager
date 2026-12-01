// Package maintenance provides the read-only temporary-file inventory used by
// the maintenance CLI.
package maintenance

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"local-ai-runtime/internal/config"
)

type Classification string

const (
	Active    Classification = "active"
	Orphan    Classification = "orphan"
	Protected Classification = "protected"
	Unknown   Classification = "unknown"
)

type PhysicalIdentity struct {
	Device    uint64 `json:"device"`
	Inode     uint64 `json:"inode"`
	Links     uint64 `json:"links"`
	Available bool   `json:"available"`
}

type File struct {
	Path              string           `json:"path"`
	Type              string           `json:"type"`
	Size              int64            `json:"size"`
	ModifiedAt        time.Time        `json:"modified_at"`
	Classification    Classification   `json:"classification"`
	Reason            string           `json:"reason"`
	Eligible          bool             `json:"eligible"`
	Identity          PhysicalIdentity `json:"identity"`
	OwnershipEvidence []string         `json:"ownership_evidence"`
}

type Omitted struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type OperationError struct {
	Path  string `json:"path,omitempty"`
	Stage string `json:"stage"`
	Error string `json:"error"`
}

type Exclusion struct {
	Required    bool   `json:"required"`
	Established bool   `json:"established"`
	Mechanism   string `json:"mechanism"`
	Reason      string `json:"reason"`
}

type Report struct {
	Command          string           `json:"command"`
	Config           string           `json:"config"`
	DryRun           bool             `json:"dry_run"`
	FilesInspected   int              `json:"files_inspected"`
	Files            []File           `json:"files"`
	Eligible         []string         `json:"eligible"`
	Omitted          []Omitted        `json:"omitted"`
	Protected        []string         `json:"protected"`
	Deleted          []string         `json:"deleted"`
	Errors           []OperationError `json:"errors"`
	RejectionReasons []string         `json:"rejection_reasons"`
	BytesPotential   int64            `json:"bytes_potential"`
	BytesDeleted     int64            `json:"bytes_deleted"`
	Exclusion        Exclusion        `json:"exclusion"`
	AuthorizedDirs   []string         `json:"authorized_directories"`
	ScanNotes        []string         `json:"scan_notes"`
}

type tempPattern struct {
	prefix string
	kind   string
}

var tempPatterns = []tempPattern{
	{prefix: ".larm-idempotency-", kind: "idempotency-temporary"},
	{prefix: ".larm-inference-journal-", kind: "inference-journal-temporary"},
	{prefix: ".larm-recovery-operator-", kind: "operator-journal-temporary"},
}

// Inspect enumerates only paths derived from the supplied configuration. It
// does not open, create, modify, or delete any discovered file.
func Inspect(configPath string, cfg config.Config) Report {
	report := Report{
		Command:          "maintenance inspect",
		Config:           configPath,
		Files:            make([]File, 0),
		Eligible:         make([]string, 0),
		Omitted:          make([]Omitted, 0),
		Protected:        make([]string, 0),
		Deleted:          make([]string, 0),
		Errors:           make([]OperationError, 0),
		RejectionReasons: make([]string, 0),
		AuthorizedDirs:   make([]string, 0),
		Exclusion: Exclusion{
			Required:    false,
			Established: false,
			Mechanism:   "not applicable to inspection",
			Reason:      "inspection is read-only",
		},
		ScanNotes: []string{
			"temporary files without persisted ownership evidence are classified as unknown",
			"identity is observational and does not make deletion race-free",
		},
	}

	protected := protectedPaths(configPath, cfg)
	for _, item := range protected {
		if file, ok, err := inspectProtected(item.path, item.kind); err != nil {
			report.Errors = append(report.Errors, OperationError{Path: item.path, Stage: "protected_lstat", Error: err.Error()})
		} else if ok {
			report.Files = append(report.Files, file)
			report.Protected = append(report.Protected, file.Path)
		}
	}

	directories := authorizedDirectories(cfg)
	for _, directory := range directories {
		report.AuthorizedDirs = append(report.AuthorizedDirs, directory.path)
		if err := inspectDirectory(directory.path, directory.patterns, &report); err != nil {
			report.Errors = append(report.Errors, OperationError{Path: directory.path, Stage: "directory_scan", Error: err.Error()})
		}
	}

	sort.Slice(report.Files, func(i, j int) bool {
		if report.Files[i].Path != report.Files[j].Path {
			return report.Files[i].Path < report.Files[j].Path
		}
		return report.Files[i].Type < report.Files[j].Type
	})
	sort.Strings(report.AuthorizedDirs)
	sort.Strings(report.Protected)
	sort.Slice(report.Omitted, func(i, j int) bool {
		if report.Omitted[i].Path != report.Omitted[j].Path {
			return report.Omitted[i].Path < report.Omitted[j].Path
		}
		return report.Omitted[i].Reason < report.Omitted[j].Reason
	})
	sort.Slice(report.Errors, func(i, j int) bool {
		if report.Errors[i].Path != report.Errors[j].Path {
			return report.Errors[i].Path < report.Errors[j].Path
		}
		return report.Errors[i].Stage < report.Errors[j].Stage
	})
	for _, file := range report.Files {
		report.FilesInspected++
		if file.Eligible {
			report.Eligible = append(report.Eligible, file.Path)
			report.BytesPotential += file.Size
		} else {
			report.Omitted = append(report.Omitted, Omitted{Path: file.Path, Reason: file.Reason})
		}
	}
	return report
}

// Cleanup performs inspection and, without an approved exclusion primitive,
// deliberately refuses every effective deletion. The refusal is part of the
// contract, not a best-effort fallback.
func Cleanup(configPath string, cfg config.Config, apply bool) Report {
	report := Inspect(configPath, cfg)
	report.Command = "maintenance cleanup"
	report.DryRun = !apply
	if apply {
		report.Exclusion = Exclusion{
			Required:    true,
			Established: false,
			Mechanism:   "none",
			Reason:      "LARM has no approved global exclusion shared with maintenance; effective deletion is blocked",
		}
		report.RejectionReasons = append(report.RejectionReasons, report.Exclusion.Reason)
		report.Errors = append(report.Errors, OperationError{Stage: "exclusion", Error: report.Exclusion.Reason})
	} else {
		report.Exclusion = Exclusion{
			Required:    false,
			Established: false,
			Mechanism:   "not applicable in dry-run",
			Reason:      "no files are modified by a dry-run",
		}
	}
	return report
}

type protectedPath struct {
	path string
	kind string
}

func protectedPaths(configPath string, cfg config.Config) []protectedPath {
	values := make(map[string]string)
	add := func(path, kind string) {
		if path == "" {
			return
		}
		path = absolute(path)
		if previous, ok := values[path]; ok && previous < kind {
			return
		}
		values[path] = kind
	}
	add(configPath, "configuration")
	add(cfg.Runtime.Binary, "runtime-binary")
	add(cfg.Recovery.JournalPath, "inference-journal")
	if cfg.Recovery.JournalPath != "" {
		add(cfg.Recovery.JournalPath+".operator.json", "operator-journal")
	}
	add(cfg.Scheduler.IdempotencyStore, "idempotency-store-leases")
	if cfg.Admin.Enabled {
		add(cfg.Admin.SocketPath, "admin-socket")
		add(cfg.Admin.PublicKeyPath, "certificate-or-public-key")
	}
	add(cfg.Server.LAN.TLS.CertFile, "certificate")
	add(cfg.Server.LAN.TLS.KeyFile, "private-key")
	for _, model := range cfg.Models {
		add(model.Path, "model-gguf")
		add(model.LogFile, "log")
	}
	result := make([]protectedPath, 0, len(values))
	for path, kind := range values {
		result = append(result, protectedPath{path: path, kind: kind})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].path != result[j].path {
			return result[i].path < result[j].path
		}
		return result[i].kind < result[j].kind
	})
	return result
}

type authorizedDirectory struct {
	path     string
	patterns []tempPattern
}

func authorizedDirectories(cfg config.Config) []authorizedDirectory {
	patterns := make(map[string]map[string]tempPattern)
	add := func(path string, allowed ...tempPattern) {
		if path == "" {
			return
		}
		path = absolute(filepath.Dir(path))
		if patterns[path] == nil {
			patterns[path] = make(map[string]tempPattern)
		}
		for _, pattern := range allowed {
			patterns[path][pattern.prefix] = pattern
		}
	}
	add(cfg.Recovery.JournalPath, tempPatterns[1], tempPatterns[2])
	add(cfg.Scheduler.IdempotencyStore, tempPatterns[0])
	result := make([]authorizedDirectory, 0, len(patterns))
	for path, byPrefix := range patterns {
		items := make([]tempPattern, 0, len(byPrefix))
		for _, pattern := range byPrefix {
			items = append(items, pattern)
		}
		sort.Slice(items, func(i, j int) bool { return items[i].prefix < items[j].prefix })
		result = append(result, authorizedDirectory{path: path, patterns: items})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].path < result[j].path })
	return result
}

func inspectProtected(path, kind string) (File, bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return File{}, false, nil
	}
	if err != nil {
		return File{}, false, err
	}
	return fileFromInfo(path, kind, info, Protected, "configured persistence or operator file; never eligible for cleanup"), true, nil
}

func inspectDirectory(path string, patterns []tempPattern, report *Report) error {
	if err := verifyDirectoryPath(path); err != nil {
		return err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		var pattern tempPattern
		found := false
		for _, candidate := range patterns {
			if strings.HasPrefix(entry.Name(), candidate.prefix) && len(entry.Name()) > len(candidate.prefix) {
				pattern, found = candidate, true
				break
			}
		}
		if !found {
			continue
		}
		fullPath := filepath.Join(path, entry.Name())
		info, statErr := os.Lstat(fullPath)
		if statErr != nil {
			report.Errors = append(report.Errors, OperationError{Path: fullPath, Stage: "entry_lstat", Error: statErr.Error()})
			continue
		}
		reason := "recognized atomic-write temporary without persisted ownership or instance identity"
		if info.Mode()&os.ModeSymlink != 0 {
			reason = "recognized temporary is a symlink; target was not followed"
		} else if !info.Mode().IsRegular() {
			reason = "recognized temporary is not a regular file"
		} else if identity := physicalIdentity(info); identity.Available && identity.Links > 1 {
			reason = "recognized temporary has multiple hard links; ownership cannot be established"
		}
		file := fileFromInfo(fullPath, pattern.kind, info, Unknown, reason)
		report.Files = append(report.Files, file)
	}
	return nil
}

func verifyDirectoryPath(path string) error {
	abs := absolute(path)
	current := string(filepath.Separator)
	parts := strings.Split(strings.TrimPrefix(abs, current), string(filepath.Separator))
	start := 0
	// macOS commonly exposes the approved system temporary root through /var,
	// which is itself a platform symlink. Treat that OS-provided prefix as the
	// root contract and reject symlinks introduced below it.
	tempRoot := absolute(os.TempDir())
	if abs == tempRoot || strings.HasPrefix(abs, tempRoot+string(filepath.Separator)) {
		current = tempRoot
		prefixParts := strings.Split(strings.TrimPrefix(tempRoot, string(filepath.Separator)), string(filepath.Separator))
		start = len(prefixParts)
	}
	for _, part := range parts[start:] {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("authorized directory contains symlink component %q", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("authorized path component %q is not a directory", current)
		}
	}
	return nil
}

func fileFromInfo(path, kind string, info os.FileInfo, classification Classification, reason string) File {
	return File{
		Path:              path,
		Type:              kind,
		Size:              info.Size(),
		ModifiedAt:        info.ModTime().UTC(),
		Classification:    classification,
		Reason:            reason,
		Eligible:          classification == Orphan,
		Identity:          physicalIdentity(info),
		OwnershipEvidence: []string{},
	}
}

func physicalIdentity(info os.FileInfo) PhysicalIdentity {
	result := PhysicalIdentity{}
	if info == nil || info.Sys() == nil {
		return result
	}
	value := reflect.ValueOf(info.Sys())
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return result
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return result
	}
	read := func(name string) (uint64, bool) {
		field := value.FieldByName(name)
		if !field.IsValid() || !field.CanInterface() {
			return 0, false
		}
		switch field.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if field.Int() < 0 {
				return 0, false
			}
			return uint64(field.Int()), true
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			return field.Uint(), true
		default:
			return 0, false
		}
	}
	var ok bool
	if result.Device, ok = read("Dev"); !ok {
		return result
	}
	if result.Inode, ok = read("Ino"); !ok {
		return result
	}
	if result.Links, ok = read("Nlink"); !ok {
		return result
	}
	result.Available = true
	return result
}

func absolute(path string) string {
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Clean(abs)
}
