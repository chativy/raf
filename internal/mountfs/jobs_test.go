package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/chativy/raf/internal/event"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/job"
	"github.com/chativy/raf/internal/status"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

func TestJobReaddirReturnsUniqueNames(t *testing.T) {
	root := t.TempDir()
	jobDir := filepath.Join(root, "jobs", "job-1")
	lower := filepath.Join(root, "lower")
	for _, directory := range []string{jobDir, filepath.Join(jobDir, "jobs"), lower} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(lower, "input.txt"), []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(lower+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, job.ConfigFileName), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("job-1", 501); err != nil {
		t.Fatal(err)
	}
	node := &jobNode{
		jobPath: "job-1",
		jobDir:  jobDir,
		control: &controller{
			identities: identities,
			adminUID:   501,
			jobsRoot:   filepath.Join(root, "jobs"),
		},
	}
	if err := node.control.ensurePhysicalControls("job-1"); err != nil {
		t.Fatal(err)
	}
	stream, errno := node.Readdir(context.Background())
	if errno != 0 {
		t.Fatal(errno)
	}
	seen := make(map[string]struct{})
	for stream.HasNext() {
		entry, errno := stream.Next()
		if errno != 0 {
			t.Fatal(errno)
		}
		if _, exists := seen[entry.Name]; exists {
			t.Fatalf("duplicate directory entry %q", entry.Name)
		}
		seen[entry.Name] = struct{}{}
	}
	for _, name := range []string{job.ConfigFileName, job.SubjobsDirName, job.PromptFileName, job.SteerFileName, "input.txt"} {
		if _, exists := seen[name]; !exists {
			t.Fatalf("missing entry %q in %v", name, seen)
		}
	}
	if _, exists := seen[job.WorkDirName]; exists {
		t.Fatalf("legacy work entry is visible in %v", seen)
	}
	if _, exists := seen[job.InquiryFileName]; exists {
		t.Fatalf("inquiry is visible outside inquiry state in %v", seen)
	}
}

func TestJobReaddirIncludesTemplateBootstrapAndConfig(t *testing.T) {
	root := t.TempDir()
	jobDir := filepath.Join(root, "jobs", "job-1")
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{jobDir, filepath.Join(jobDir, "jobs"), templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(templateDir, job.ConfigFileName), []byte(`{"maxTurns":19}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, "input.txt"), []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	node := &jobNode{
		jobPath: "job-1",
		jobDir:  jobDir,
		control: &controller{
			identities: identities,
			adminUID:   501,
			jobsRoot:   filepath.Join(root, "jobs"),
		},
	}
	stream, errno := node.Readdir(context.Background())
	if errno != 0 {
		t.Fatal(errno)
	}
	seen := make(map[string]struct{})
	for stream.HasNext() {
		entry, errno := stream.Next()
		if errno != 0 {
			t.Fatal(errno)
		}
		seen[entry.Name] = struct{}{}
	}
	for _, name := range []string{job.ConfigFileName, job.TemplateFileName, "input.txt"} {
		if _, exists := seen[name]; !exists {
			t.Fatalf("missing entry %q in %v", name, seen)
		}
	}
}

func TestPopulateNewJobStartsUnconfigured(t *testing.T) {
	root := t.TempDir()
	jobsRoot := filepath.Join(root, "jobs")
	jobDir := filepath.Join(jobsRoot, "job-1")
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("job-1", 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		identities: identities,
		adminUID:   501,
		jobsRoot:   jobsRoot,
	}
	if err := control.populateNewJob(jobDir, "job-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(jobDir, job.ConfigFileName)); !os.IsNotExist(err) {
		t.Fatalf("physical job config exists: %v", err)
	}
	if info, err := os.Stat(filepath.Join(jobDir, job.TemplateFileName)); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Fatalf("template bootstrap: info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(root, "templates", "repository")); !os.IsNotExist(err) {
		t.Fatalf("default template was created: %v", err)
	}
}

func TestJobConfigUsesTemplateOverlay(t *testing.T) {
	root := t.TempDir()
	jobsRoot := filepath.Join(root, "jobs")
	jobDir := filepath.Join(jobsRoot, "job-1")
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{jobDir, filepath.Join(jobDir, "jobs"), templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	original := `{"maxTurns":13}`
	if err := os.WriteFile(filepath.Join(templateDir, job.ConfigFileName), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.ConfigFileName), []byte(`{"maxTurns":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("job-1", 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		identities: identities,
		adminUID:   501,
		jobsRoot:   jobsRoot,
	}
	loopback, err := fs.NewLoopbackRoot(jobsRoot)
	if err != nil {
		t.Fatal(err)
	}
	fileSystem := fs.NewNodeFS(newRoot(root, loopback, control), &fs.Options{})
	ctx := context.Background()
	var jobsEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: 1}, "jobs", &jobsEntry); errno != 0 {
		t.Fatal(errno)
	}
	var jobEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: jobsEntry.NodeId}, "job-1", &jobEntry); errno != 0 {
		t.Fatal(errno)
	}
	var configEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: jobEntry.NodeId}, job.ConfigFileName, &configEntry); errno != 0 {
		t.Fatal(errno)
	}
	read := func() string {
		t.Helper()
		var openOut fuse.OpenOut
		if errno := fileSystem.Open(ctx, &fuse.OpenIn{
			InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
			Flags:    uint32(os.O_RDONLY),
		}, &openOut); errno != 0 {
			t.Fatal(errno)
		}
		defer fileSystem.Release(ctx, &fuse.ReleaseIn{
			InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
			Fh:       openOut.Fh,
		})
		buffer := make([]byte, 4096)
		result, errno := fileSystem.Read(ctx, &fuse.ReadIn{
			InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
			Fh:       openOut.Fh,
			Size:     uint32(len(buffer)),
		}, buffer)
		if errno != 0 {
			t.Fatal(errno)
		}
		data, errno := result.Bytes(buffer)
		if errno != 0 {
			t.Fatal(errno)
		}
		return string(data)
	}
	if value := read(); value != original {
		t.Fatalf("initial config = %q", value)
	}

	replacement := `{"maxTurns":31}`
	var openOut fuse.OpenOut
	if errno := fileSystem.Open(ctx, &fuse.OpenIn{
		InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
		Flags:    uint32(os.O_WRONLY | os.O_TRUNC),
	}, &openOut); errno != 0 {
		t.Fatal(errno)
	}
	written, errno := fileSystem.Write(ctx, &fuse.WriteIn{
		InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
		Fh:       openOut.Fh,
	}, []byte(replacement))
	if errno != 0 || written != uint32(len(replacement)) {
		t.Fatalf("write = %d, %v", written, errno)
	}
	fileSystem.Release(ctx, &fuse.ReleaseIn{
		InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
		Fh:       openOut.Fh,
	})
	if value := read(); value != replacement {
		t.Fatalf("updated config = %q", value)
	}
	if data, err := os.ReadFile(filepath.Join(templateDir, job.ConfigFileName)); err != nil || string(data) != original {
		t.Fatalf("template config changed: %q, %v", data, err)
	}

	atomic := `{"maxTurns":47}`
	var createOut fuse.CreateOut
	if errno := fileSystem.Create(ctx, &fuse.CreateIn{
		InHeader: fuse.InHeader{NodeId: jobEntry.NodeId},
		Flags:    uint32(os.O_WRONLY | os.O_CREATE | os.O_TRUNC),
		Mode:     0o644,
	}, "config.json.123.tmp", &createOut); errno != 0 {
		t.Fatal(errno)
	}
	written, errno = fileSystem.Write(ctx, &fuse.WriteIn{
		InHeader: fuse.InHeader{NodeId: createOut.NodeId},
		Fh:       createOut.Fh,
	}, []byte(atomic))
	if errno != 0 || written != uint32(len(atomic)) {
		t.Fatalf("atomic write = %d, %v", written, errno)
	}
	fileSystem.Release(ctx, &fuse.ReleaseIn{
		InHeader: fuse.InHeader{NodeId: createOut.NodeId},
		Fh:       createOut.Fh,
	})
	if errno := fileSystem.Rename(ctx, &fuse.RenameIn{
		InHeader: fuse.InHeader{NodeId: jobEntry.NodeId},
		Newdir:   jobEntry.NodeId,
	}, "config.json.123.tmp", job.ConfigFileName); errno != 0 {
		t.Fatal(errno)
	}
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: jobEntry.NodeId}, job.ConfigFileName, &configEntry); errno != 0 {
		t.Fatal(errno)
	}
	if value := read(); value != atomic {
		t.Fatalf("atomic config = %q", value)
	}
}

func TestEmptyTemplateAllowsLocalConfigAndFiles(t *testing.T) {
	root := t.TempDir()
	jobsRoot := filepath.Join(root, "jobs")
	jobDir := filepath.Join(jobsRoot, "job-1")
	for _, directory := range []string{jobDir, filepath.Join(jobDir, "jobs")} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("job-1", 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		identities: identities,
		adminUID:   501,
		jobsRoot:   jobsRoot,
	}
	if err := control.ensurePhysicalControls("job-1"); err != nil {
		t.Fatal(err)
	}
	loopback, err := fs.NewLoopbackRoot(jobsRoot)
	if err != nil {
		t.Fatal(err)
	}
	fileSystem := fs.NewNodeFS(newRoot(root, loopback, control), &fs.Options{})
	ctx := context.Background()
	var jobsEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: 1}, "jobs", &jobsEntry); errno != 0 {
		t.Fatal(errno)
	}
	var jobEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: jobsEntry.NodeId}, "job-1", &jobEntry); errno != 0 {
		t.Fatal(errno)
	}
	create := func(name, content string) {
		t.Helper()
		var out fuse.CreateOut
		if errno := fileSystem.Create(ctx, &fuse.CreateIn{
			InHeader: fuse.InHeader{NodeId: jobEntry.NodeId},
			Flags:    uint32(os.O_WRONLY | os.O_CREATE | os.O_TRUNC),
			Mode:     0o644,
		}, name, &out); errno != 0 {
			t.Fatal(errno)
		}
		written, errno := fileSystem.Write(ctx, &fuse.WriteIn{
			InHeader: fuse.InHeader{NodeId: out.NodeId},
			Fh:       out.Fh,
		}, []byte(content))
		if errno != 0 || written != uint32(len(content)) {
			t.Fatalf("write %s = %d, %v", name, written, errno)
		}
		fileSystem.Release(ctx, &fuse.ReleaseIn{
			InHeader: fuse.InHeader{NodeId: out.NodeId},
			Fh:       out.Fh,
		})
	}
	create(job.ConfigFileName, `{"maxTurns":37}`)
	create("note.txt", "local working set")
	config, prepared, err := control.loadWorkspace(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 37 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
	expectedLower, err := filepath.EvalSymlinks(filepath.Join(prepared.View, job.EmptyLowerDirName))
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Lower != expectedLower {
		t.Fatalf("lower = %q, want %q", prepared.Lower, expectedLower)
	}
	if data, err := os.ReadFile(filepath.Join(jobDir, job.UpperDirName, "note.txt")); err != nil || string(data) != "local working set" {
		t.Fatalf("local file = %q, %v", data, err)
	}
}

func TestTemplatePromptRunsAfterBootstrapClose(t *testing.T) {
	root := t.TempDir()
	jobsRoot := filepath.Join(root, "jobs")
	jobDir := filepath.Join(jobsRoot, "job-1")
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{jobDir, filepath.Join(jobDir, "jobs"), templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(templateDir, job.PromptFileName), []byte("Summarize @./input.txt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, "input.txt"), []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("job-1", 501); err != nil {
		t.Fatal(err)
	}
	journal, err := event.OpenJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	control := &controller{
		journal:    journal,
		identities: identities,
		adminUID:   501,
		jobsRoot:   jobsRoot,
	}
	if err := control.ensurePhysicalControls("job-1"); err != nil {
		t.Fatal(err)
	}
	node := &templateNode{
		jobPath: "job-1",
		jobDir:  jobDir,
		path:    filepath.Join(jobDir, job.TemplateFileName),
		control: control,
	}
	handle, _, errno := node.Open(context.Background(), uint32(os.O_WRONLY|os.O_TRUNC))
	if errno != 0 {
		t.Fatal(errno)
	}
	templateHandle, ok := handle.(*templateHandle)
	if !ok {
		t.Fatalf("handle type = %T", handle)
	}
	content := templateDir + "\n"
	written, errno := templateHandle.Write(context.Background(), []byte(content), 0)
	if errno != 0 || written != uint32(len(content)) {
		t.Fatalf("write = %d, %v", written, errno)
	}
	if errno := templateHandle.Release(context.Background()); errno != 0 {
		t.Fatal(errno)
	}
	record, err := status.Read(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != status.Queued {
		t.Fatalf("status = %s", record.Status)
	}
	if data, err := os.ReadFile(filepath.Join(jobDir, job.PromptFileName)); err != nil || string(data) != "Summarize @./input.txt" {
		t.Fatalf("job prompt = %q, %v", data, err)
	}
}

func TestInvalidTemplateStillListsRecoveryControls(t *testing.T) {
	root := t.TempDir()
	jobDir := filepath.Join(root, "jobs", "job-1")
	for _, directory := range []string{jobDir, filepath.Join(jobDir, "jobs")} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte("missing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("job-1", 501); err != nil {
		t.Fatal(err)
	}
	node := &jobNode{
		jobPath: "job-1",
		jobDir:  jobDir,
		control: &controller{
			identities: identities,
			adminUID:   501,
			jobsRoot:   filepath.Join(root, "jobs"),
		},
	}
	stream, errno := node.Readdir(context.Background())
	if errno != 0 {
		t.Fatal(errno)
	}
	seen := make(map[string]struct{})
	for stream.HasNext() {
		entry, errno := stream.Next()
		if errno != 0 {
			t.Fatal(errno)
		}
		seen[entry.Name] = struct{}{}
	}
	for _, name := range []string{job.TemplateFileName, job.PromptFileName, job.SteerFileName} {
		if _, exists := seen[name]; !exists {
			t.Fatalf("missing recovery control %q in %v", name, seen)
		}
	}
	if _, exists := seen[job.ConfigFileName]; exists {
		t.Fatalf("invalid template exposed fallback config in %v", seen)
	}
}

func TestControlTemporaryNames(t *testing.T) {
	for _, name := range []string{"status.json.123.tmp", "config.json.tmp", ".template.tmp", "response.md.123.tmp", "inquiry.123.tmp", "done~"} {
		if !isControlTemporaryName(name) {
			t.Fatalf("%q was not recognized", name)
		}
	}
	for _, name := range []string{"notes.txt.tmp", "statuses.json.123.tmp", "normal.txt"} {
		if isControlTemporaryName(name) {
			t.Fatalf("%q was recognized", name)
		}
	}
}
