package cfgfile_test

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"
	"testing"

	"github.com/djylb/cfgfile"
)

type auditCredential struct {
	Name   string `json:"name"`
	Secret string `json:"secret" secret:"true"`
}

type auditContainers struct {
	List    []auditCredential          `json:"list"`
	Array   [1]auditCredential         `json:"array"`
	Map     map[string]auditCredential `json:"map"`
	Numbers map[int]auditCredential    `json:"numbers"`
	Any     any                        `json:"any"`
	Bytes   []byte                     `json:"bytes"`
}

func (c *auditContainers) Defaults() {
	v := auditCredential{Name: "visible", Secret: "fixture-secret"}
	c.List = []auditCredential{v}
	c.Array = [1]auditCredential{v}
	c.Map = map[string]auditCredential{"entry": v}
	c.Numbers = map[int]auditCredential{7: v}
	c.Any = &v
	c.Bytes = []byte("public")
}

func TestAuditRedactedContainerSecrets(t *testing.T) {
	var v auditContainers
	v.Defaults()
	b, err := json.Marshal(cfgfile.Redacted(&v))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "fixture-secret") {
		t.Fatal("nested secret field was not redacted")
	}
	if strings.Count(string(b), "[redacted]") != 5 || strings.Count(string(b), "visible") != 5 {
		t.Fatalf("unexpected redacted structure: %s", b)
	}
	if !strings.Contains(string(b), `"bytes":"cHVibGlj"`) {
		t.Fatal("byte slice lost its JSON representation")
	}
	if v.List[0].Secret != "fixture-secret" || v.Map["entry"].Secret != "fixture-secret" {
		t.Fatal("redaction changed the caller's value")
	}
}

func TestAuditTemplateContainerSecrets(t *testing.T) {
	b, err := cfgfile.Template[auditContainers](nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "fixture-secret") {
		t.Fatal("nested secret default was written to template")
	}
	std, err := cfgfile.ToJSON(b, "")
	if err != nil {
		t.Fatal(err)
	}
	var got auditContainers
	if err := json.Unmarshal(std, &got); err != nil {
		t.Fatal(err)
	}
	if got.List[0].Secret != "" || got.Array[0].Secret != "" || got.Map["entry"].Secret != "" || got.Numbers[7].Secret != "" {
		t.Fatal("secret defaults not cleared")
	}
	if got.List[0].Name != "visible" || string(got.Bytes) != "public" {
		t.Fatal("non-secret defaults changed")
	}
}

type auditShared struct {
	Value int `json:"value"`
}
type auditLeft struct{ auditShared }
type auditRight struct{ auditShared }
type auditDiamond struct {
	auditLeft
	auditRight
}

func TestAuditEmbeddedDiamondMatchesJSON(t *testing.T) {
	fields, err := cfgfile.Fields[auditDiamond](nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 0 {
		t.Fatalf("ambiguous embedded fields exposed: %+v", fields)
	}
	_, err = cfgfile.Load[auditDiamond](write(t, `{"value":7}`), nil)
	if !errors.Is(err, cfgfile.ErrUnknown) {
		t.Fatalf("ambiguous value should be rejected instead of silently ignored: %v", err)
	}
}

func TestAuditUnknownWarnRejectsCaseAlias(t *testing.T) {
	type config struct {
		Port int `json:"port"`
	}
	_, err := cfgfile.Load[config](write(t, `{"Port":7}`), &cfgfile.Options{Unknown: cfgfile.UnknownWarn})
	if !errors.Is(err, cfgfile.ErrUnknown) {
		t.Fatalf("case mismatch should not alter a known field: %v", err)
	}
}

func BenchmarkAuditRedactedContainers(b *testing.B) {
	var v auditContainers
	v.Defaults()
	b.ReportAllocs()
	for b.Loop() {
		_ = cfgfile.Redacted(&v)
	}
}

func BenchmarkAuditFieldsDiamond(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		_, _ = cfgfile.Fields[auditDiamond](nil)
	}
}

func TestAuditFlagsHideContainerSecretDefaults(t *testing.T) {
	flags := flag.NewFlagSet("audit", flag.ContinueOnError)
	if err := cfgfile.DefineFlags[auditContainers](flags, nil); err != nil {
		t.Fatal(err)
	}
	flags.VisitAll(func(f *flag.Flag) {
		if strings.Contains(f.DefValue, "fixture-secret") {
			t.Errorf("secret default exposed by flag %q", f.Name)
		}
	})
}

type auditMarshalFailure string

func (v auditMarshalFailure) MarshalJSON() ([]byte, error) {
	return nil, errors.New(string(v))
}

func TestAuditRedactedDoesNotReturnEncodingError(t *testing.T) {
	v := struct {
		Value auditMarshalFailure `json:"value"`
	}{Value: "fixture-secret"}
	if strings.Contains(fmt.Sprint(cfgfile.Redacted(&v)), "fixture-secret") {
		t.Fatal("encoding error text escaped the redaction boundary")
	}
}

func TestAuditCompositeSecretFlagErrorsStayPrivate(t *testing.T) {
	type credential struct {
		Secret int `json:"secret" secret:"true"`
	}
	type config struct {
		Items []credential `json:"items"`
	}
	flags := flag.NewFlagSet("audit", flag.ContinueOnError)
	var out strings.Builder
	flags.SetOutput(&out)
	if err := cfgfile.DefineFlags[config](flags, nil); err != nil {
		t.Fatal(err)
	}
	if err := flags.Parse([]string{`-items=[{"secret":"fixture-secret"}]`}); err != nil {
		t.Fatal("composite secret validation should be delayed until Load")
	}
	_, err := cfgfile.Load[config]("", &cfgfile.Options{Flags: flags})
	if err == nil || strings.Contains(err.Error()+out.String(), "fixture-secret") {
		t.Fatal("composite secret validation did not stay private")
	}
}

type auditTextKey int

func (k auditTextKey) MarshalText() ([]byte, error) {
	return []byte(fmt.Sprintf("key-%d", k)), nil
}

func TestAuditRedactionKeepsJSONMapKeys(t *testing.T) {
	v := struct {
		Text map[auditTextKey]auditCredential `json:"text"`
		Raw  map[string]auditCredential       `json:"raw"`
	}{
		Text: map[auditTextKey]auditCredential{2: {Name: "visible", Secret: "fixture-secret"}},
		Raw:  map[string]auditCredential{"\xff\xfe": {Name: "visible", Secret: "fixture-secret"}},
	}
	b, err := json.Marshal(cfgfile.Redacted(&v))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Text map[string]auditCredential `json:"text"`
		Raw  map[string]auditCredential `json:"raw"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Text["key-2"].Secret != "[redacted]" || got.Raw["\ufffd\ufffd"].Secret != "[redacted]" {
		t.Fatalf("map keys or redaction changed: %s", b)
	}
}

type auditPublicJSON []int

func (auditPublicJSON) MarshalJSON() ([]byte, error) {
	return []byte(`{"value":1e3,"text":"<public>"}`), nil
}

type auditFlagFormats struct {
	Any  any             `json:"any"`
	Data auditPublicJSON `json:"data"`
	Map  map[string]int  `json:"map"`
}

func (v *auditFlagFormats) Defaults() {
	v.Any = "public"
	v.Data = auditPublicJSON{1}
	v.Map = map[string]int{"<public>": 1}
}

func TestAuditPublicFlagDefaultsKeepEncoding(t *testing.T) {
	flags := flag.NewFlagSet("audit", flag.ContinueOnError)
	if err := cfgfile.DefineFlags[auditFlagFormats](flags, nil); err != nil {
		t.Fatal(err)
	}
	var v auditFlagFormats
	v.Defaults()
	for name, value := range map[string]any{"any": v.Any, "data": v.Data, "map": v.Map} {
		want, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if got := flags.Lookup(name).DefValue; got != string(want) {
			t.Errorf("default %s=%q, want %q", name, got, want)
		}
	}
}

type auditEmbeddedSecret struct {
	Value string `json:"value"`
}

type auditEmbeddedConfig struct {
	auditEmbeddedSecret `secret:"true"`
}

func (v *auditEmbeddedConfig) Defaults() { v.Value = "fixture-secret" }

func TestAuditAnonymousSecretTagIsInherited(t *testing.T) {
	var v auditEmbeddedConfig
	v.Defaults()
	b, err := json.Marshal(cfgfile.Redacted(&v))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "fixture-secret") {
		t.Error("anonymous secret ancestor was not redacted")
	}
	b, err = cfgfile.Template[auditEmbeddedConfig](nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "fixture-secret") {
		t.Error("anonymous secret ancestor was written to template")
	}
	flags := flag.NewFlagSet("audit", flag.ContinueOnError)
	if err := cfgfile.DefineFlags[auditEmbeddedConfig](flags, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(flags.Lookup("value").DefValue, "fixture-secret") {
		t.Error("anonymous secret ancestor was exposed by flag usage")
	}
}

type auditQuotedSecret struct {
	Count int     `json:"count,string" secret:"true"`
	Ready bool    `json:"ready,string" secret:"true"`
	Name  string  `json:"name,string"  secret:"true"`
	Ratio float64 `json:"ratio,string" secret:"true"`
	Maybe *int    `json:"maybe,string" secret:"true"`
}

type auditQuotedConfig struct {
	Values []auditQuotedSecret `json:"values"`
}

func (c *auditQuotedConfig) Defaults() {
	value := 7
	c.Values = []auditQuotedSecret{{Count: 7, Ready: true, Name: "fixture-secret", Ratio: 1.5, Maybe: &value}}
}

func TestAuditTemplateQuotedSecretsRoundTrip(t *testing.T) {
	b, err := cfgfile.Template[auditQuotedConfig](nil)
	if err != nil {
		t.Fatal(err)
	}
	std, err := cfgfile.ToJSON(b, "")
	if err != nil {
		t.Fatal(err)
	}
	var got auditQuotedConfig
	if err := json.Unmarshal(std, &got); err != nil {
		t.Fatalf("template does not decode into its declared type: %v", err)
	}
	if len(got.Values) != 1 || got.Values[0] != (auditQuotedSecret{}) {
		t.Fatal("quoted secret fields did not load as their zero values")
	}
}

type auditTextScalar int

func (v *auditTextScalar) MarshalText() ([]byte, error) {
	return []byte(fmt.Sprintf("value:%d", *v)), nil
}

func (v *auditTextScalar) UnmarshalText(b []byte) error {
	var n int
	if _, err := fmt.Sscanf(string(b), "value:%d", &n); err != nil {
		return err
	}
	*v = auditTextScalar(n)
	return nil
}

type auditPointerEncodingConfig struct {
	Values []struct {
		Value auditTextScalar `json:"value" secret:"true"`
	} `json:"values"`
}

func (c *auditPointerEncodingConfig) Defaults() {
	c.Values = append(c.Values, struct {
		Value auditTextScalar `json:"value" secret:"true"`
	}{Value: 7})
}

func TestAuditTemplatePointerTextEncodingRoundTrip(t *testing.T) {
	b, err := cfgfile.Template[auditPointerEncodingConfig](nil)
	if err != nil {
		t.Fatal(err)
	}
	std, err := cfgfile.ToJSON(b, "")
	if err != nil {
		t.Fatal(err)
	}
	var got auditPointerEncodingConfig
	if err := json.Unmarshal(std, &got); err != nil {
		t.Fatalf("template lost pointer receiver encoding: %v", err)
	}
	if len(got.Values) != 1 || got.Values[0].Value != 0 {
		t.Fatal("custom encoded secret did not load as zero")
	}
}
