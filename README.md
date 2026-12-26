# cfgfile

**Read a JSON config file with comments into a Go struct, and write changes back
without losing the user's comments and layout.**

Use it when your program has a config file that

- people edit by hand and the program edits too, such as a settings page that
  changes one value in a file full of notes;
- also takes values from environment variables and flags;
- should be reloaded while the program runs;
- will change its shape over time, so that old files need a migration.

It reads one format, JWCC: JSON with `//` and `/* */` comments and trailing
commas. It does not read YAML or TOML, and one file holds everything: there are
no includes. For a file that only the program reads and writes, `encoding/json`
is enough.

What you get:

- A save writes only the members that changed. Comments, order, encoding and
  line endings of the rest stay.
- A save refuses to overwrite an edit that somebody else made since the file was
  read (`ErrConflict`).
- Files are replaced atomically, so a crash leaves the old or the new file.
- Migrations work on the parsed file, so comments survive them too.
- While watching, a broken edit is reported and the last valid value stays.

```sh
go get github.com/djylb/cfgfile
```

Requires Go 1.26.

## Example

```go
type AppConfig struct {
	Listen string `doc:"address to listen on" json:"listen"`
	Log    struct {
		Level string `doc:"debug, info, warn or error" json:"level"`
	} `json:"log"`
}

func (c *AppConfig) Defaults() {
	c.Listen = "127.0.0.1:8080"
	c.Log.Level = "info"
}
```

```go
f, err := cfgfile.Open[AppConfig](path, &cfgfile.Options{Version: 1})
if err != nil {
	fmt.Println(err)
	return
}
cfg := f.Value()
fmt.Println(cfg.Listen, cfg.Log.Level)

cfg.Log.Level = "debug"
if err := f.Save(&cfg); err != nil { // everything else in the file stays
	fmt.Println(err)
	return
}
```

Values apply in this order, later ones winning: `Defaults`, the file, environment
variables, flags. Then `Validate() error` runs if the type has it. The names
follow the path in the file: `log.level` is the flag `-log.level` and, with
`EnvPrefix: "APP_"`, the variable `APP_LOG_LEVEL`.

## Packages and commands

| You want | Take |
| --- | --- |
| a typed config file | `cfgfile` |
| to parse and edit such JSON yourself | `cfgfile/jwcc` |
| to keep program state, such as a checkpoint, in a directory | `cfgfile/statefile` |
| to format config files | `go run github.com/djylb/cfgfile/cmd/cfgfile-fmt -w app.jsonc` |
| completion and checks in an editor | `go run github.com/djylb/cfgfile/cmd/cfgfile-schema -type AppConfig -o app.schema.json` |

## Good to know

- A missing file is no error: you get the defaults. `CreateFile` writes a
  commented template.
- A member the struct does not have is an error, which catches typos. Set
  `Options.Unknown` to get a warning instead.
- `Value` returns a shallow copy. Copy maps and slices before you change them.
- `Save` refuses to write a value that a flag or a variable supplied; use
  `SaveOverridden` if you mean it.
- Log `Redacted`, not the value, when fields hold secrets.

See the [API reference](https://pkg.go.dev/github.com/djylb/cfgfile) for the rest.

## License

[Apache-2.0](LICENSE)
