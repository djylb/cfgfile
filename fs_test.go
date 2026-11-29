package cfgfile_test

import (
	"errors"
	"io"
	"io/fs"
	"reflect"
	"testing"

	"github.com/djylb/cfgfile"
	"github.com/djylb/cfgfile/jwcc"
	"github.com/djylb/lifecycle/rt"
)

type publishFS struct {
	*rt.MemoryFS
	syncErr error
	events  []string
}

func (f *publishFS) Lock(name string) (io.Closer, error) {
	f.events = append(f.events, "lock "+name)
	return f.MemoryFS.Lock(name)
}

func (f *publishFS) Replace(from, to string) error {
	f.events = append(f.events, "replace "+to)
	return f.MemoryFS.Replace(from, to)
}

func (f *publishFS) SyncDir(name string) error {
	f.events = append(f.events, "sync "+name)
	if f.syncErr != nil {
		return f.syncErr
	}
	return f.MemoryFS.SyncDir(name)
}

func TestInjectedFileSystem(t *testing.T) {
	type config struct {
		Port int `json:"port"`
	}
	fsys := &publishFS{MemoryFS: new(rt.MemoryFS)}
	must(t, fsys.MkdirAll("etc", 0o700))
	const name = "etc/app.jsonc"
	opts := &cfgfile.Options{FS: fsys, LockWrites: true}
	must(t, cfgfile.CreateFile[config](name, opts))
	file, err := cfgfile.Open[config](name, opts)
	must(t, err)
	fsys.events = nil
	fsys.syncErr = errors.New("directory sync failed")
	err = file.Save(&config{Port: 8080})
	if !errors.Is(err, cfgfile.ErrNotDurable) || !errors.Is(err, fsys.syncErr) {
		t.Fatalf("Save: %v", err)
	}
	if want := []string{"lock " + name + ".lock", "replace " + name, "sync etc"}; !reflect.DeepEqual(fsys.events, want) {
		t.Fatalf("operations = %v, want %v", fsys.events, want)
	}
	if got := file.Value().Port; got != 8080 {
		t.Fatalf("port after publication = %d", got)
	}
	lock, err := fsys.MemoryFS.Lock(name + ".lock")
	must(t, err)
	must(t, lock.Close())

	fsys.syncErr = nil
	must(t, cfgfile.WriteFileWithOptions(name, []byte(`{"port":8081}`), 0o644, cfgfile.WriteOptions{
		FS: fsys, ReplacePermissions: true,
	}))
	must(t, file.Reload())
	if got := file.Value().Port; got != 8081 {
		t.Fatalf("port after reload = %d", got)
	}
	stat, err := fsys.Stat(name)
	must(t, err)
	if got := stat.Mode().Perm(); got != fs.FileMode(0o644) {
		t.Fatalf("mode = %o", got)
	}
}

func TestInjectedMigrationBackupSyncFailure(t *testing.T) {
	type config struct{}
	fsys := &publishFS{MemoryFS: new(rt.MemoryFS)}
	const name = "app.jsonc"
	const original = `{"version":1}`
	must(t, fsys.WriteFile(name, []byte(original), 0o600))
	fsys.syncErr = errors.New("backup directory sync failed")
	opts := &cfgfile.Options{
		FS: fsys, Persist: true, LockWrites: true, Version: 2,
		Migrations: map[int]cfgfile.Migration{1: func(*jwcc.Value) error { return nil }},
	}
	result, err := cfgfile.Load[config](name, opts)
	must(t, err)
	if result.Persisted || len(result.Warnings) != 1 ||
		!errors.Is(result.Warnings[0], cfgfile.ErrNotPersisted) ||
		!errors.Is(result.Warnings[0], fsys.syncErr) {
		t.Fatalf("persisted = %v, warnings = %v", result.Persisted, result.Warnings)
	}
	data, err := fsys.ReadFile(name)
	must(t, err)
	if string(data) != original {
		t.Fatalf("configuration after failed backup sync = %q", data)
	}
}

func TestInjectedUpdateCallbackCanReload(t *testing.T) {
	type config struct{}
	var fsys rt.MemoryFS
	const name = "app.jsonc"
	must(t, fsys.WriteFile(name, []byte("{}"), 0o600))
	file, err := cfgfile.Open[config](name, &cfgfile.Options{FS: &fsys, LockWrites: true})
	must(t, err)
	must(t, file.Update(func(*jwcc.Value) error { return file.Reload() }))
}
