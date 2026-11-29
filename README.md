# cfgfile

Use cfgfile to load, validate, migrate and edit typed configuration in
JWCC (JSON with comments and trailing commas). Requires Go 1.26 or later.

## Install

```sh
go get github.com/djylb/cfgfile
```

## Open and save a configuration

```go
type Config struct {
    Port int `json:"port" doc:"HTTP port"`
}

func (c *Config) Defaults() { c.Port = 8080 }

func setPort(path string, port int) error {
    f, err := cfgfile.Open[Config](path, nil)
    if err != nil {
        return err
    }
    cfg := f.Value()
    cfg.Port = port
    return f.Save(&cfg)
}
```

Use `Load[Config]` when you only need the result of a read. `Open` keeps the
last result and the baseline for edits. A missing file starts with defaults.
Use `CreateFile[Config]` to create a documented template exclusively, or
`Template[Config]` to get the template bytes. Treat `File.Result()` as
read-only and copy maps or slices from `File.Value()` before editing them.

Loading applies defaults, file contents, environment variables and flags
in that order, then checks validation tags and calls `Validate() error`
when implemented. Set `Options.EnvPrefix` to enable environment variables.
Pass a parsed `flag.FlagSet` in `Options.Flags`; `DefineFlags[Config]` can
register flags before parsing. Use `File.Source` to inspect a value's origin
and `Redacted` before logging a configuration.

Set `Options.Version` to require a version member and register each
migration in `Options.Migrations` by its starting version. Enable
`Options.Persist` to save migrations during loading and check
`Result.Warnings` for persistence errors.

## Edit and publish

`File.Save` writes changed members and preserves untouched bytes, comments,
encoding and line endings. Use `File.Update` to edit the syntax tree directly.
Call `Reload` and reapply your edit after `ErrConflict`. Use
`SaveOverridden` to explicitly write a changed value supplied by a flag or
environment variable.

Set `Options.LockWrites` for cooperating writers sharing a path.
They wait for the advisory lock and leave its `.lock` file in place.
Platforms without advisory locking skip that lock.

Use `WriteFile` for complete byte slices and `WriteFileFunc` for streaming
writes. They preserve an existing file's mode and follow a final native
symbolic link. Use `WriteOptions.ReplacePermissions` with
`WriteFileWithOptions` or `WriteFileFuncWithOptions` to apply the supplied
mode and replace the final entry. If an atomic write returns
`ErrNotDurable`, the new contents are visible and the directory sync failed.

Set `Options.FS` for configuration operations and `WriteOptions.FS` for
standalone atomic writes. With an injected filesystem, use slash-separated
names relative to its root, such as `etc/app.jsonc`. The filesystem supplies
read, create, lock, replace and sync operations and governs link resolution.
Leave these fields nil to use native paths.

## Watch for changes

Call `f.Watch(ctx, cfgfile.WatchOptions[Config]{OnChange: onChange,
OnError: onError})` to poll and debounce edits. Call `Watcher.Reload` to
request an immediate reload. The latest valid value stays in effect after
a read or validation error. Cancel the context or call `Close` to stop the
watcher, and receive from `Done()` to wait for it to exit. Set
`WatchOptions.Clock` to drive polling in tests.

## Format and generate a schema

```sh
go run github.com/djylb/cfgfile/cmd/cfgfile-fmt -w app.jsonc
go run github.com/djylb/cfgfile/cmd/cfgfile-schema -type Config -o app.schema.json
```

Set the configuration's `"$schema"` member to the schema's location for
editor integration. For in-memory editing, use the `jwcc` package to
parse, edit, pack, standardize or format a document.

## Store application state

```go
type Checkpoint struct {
    Version int `json:"version"`
    Offset  int `json:"offset"`
}

func saveCheckpoint(root string, offset int) error {
    dir := statefile.Open(statefile.OSFS{Root: root}, statefile.Options{})
    return dir.PutSync("checkpoint.json", Checkpoint{Version: 1, Offset: offset}, 0o600)
}
```

Use `Load("checkpoint.json", 1, &checkpoint)` to read a versioned value,
or `ReadFile` and `WriteFile` for raw bytes. Use `Put` to queue updates and
`Flush` to write them synchronously. To flush periodically, run `Run(ctx)`
in a task your application owns. Paths are slash-separated and relative to
the state directory. Use `Sub` for a directory view and `Cache` for
disposable data. For exclusive access, call `Lock` and close the returned
handle at the end of the operation; the lock file exists only while held.
