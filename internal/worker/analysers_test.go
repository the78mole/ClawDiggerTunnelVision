package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/analysers"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/engine"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// The real analysers in their container, which tests/engine.sh starts.

// example is a piece of code with the rule that has to report it. Without one, nothing may be reported.
type example struct{ code, rule string }

var rustExamples = []example{
	{`fn a(m: &Mutex<i32>) { let _ = m.lock().unwrap(); }`, "lock-dropped-at-once"},
	{`fn a(m: &Mutex<i32>) { let _guard = m.lock().unwrap(); }`, ""},
	{`async fn a(m: &Mutex<i32>) { let mut g = m.lock().unwrap(); b().await; *g = 1; }`, "lock-held-across-await"},
	{`async fn a(m: &Mutex<i32>) { let mut g = m.lock().unwrap(); if *g > 0 { b().await?; } }`, "lock-held-across-await"},
	{`async fn a(m: &Mutex<i32>) { let mut g = m.lock().unwrap(); *g = 1; drop(g); b().await; }`, ""},
	{`async fn a(m: &Mutex<i32>) { let mut g = m.lock().unwrap(); b().await; drop(g); }`, "lock-held-across-await"},
	{`async fn a(m: &Mutex<i32>) { let mut g = m.lock().unwrap(); tokio::spawn(async { b().await }); *g = 1; }`, ""},
	{`fn a() -> Result<()> { f.read(&mut b)?; Ok(()) }`, "io-amount-ignored"},
	{`async fn a() { f.write(&b).await.unwrap(); }`, "io-amount-ignored"},
	{`fn a() { let _ = f.write(&b)?; }`, "io-amount-ignored"},
	{`fn a() -> Result<()> { let n = f.read(&mut b)?; f.write_all(&b)?; register.write(|w| w.on()); Ok(()) }`, ""},
	{`fn a() { for line in reader.lines().flatten() {} }`, "lines-skip-errors"},
	{`fn a() { for line in reader.lines().map_while(Result::ok) {} }`, ""},
	{`fn a() { File::options().write(true).create(true).open(p)?; }`, "old-content-kept"},
	{`fn a() { File::options().write(true).create(true).truncate(true).open(p)?; }`, ""},
	{`async fn a() { std::thread::sleep(d); }`, "blocking-sleep-in-async"},
	{`async fn a() { spawn_blocking(|| thread::sleep(d)).await; }`, ""},
	{`fn a() { thread::sleep(d); }`, ""},
	{`fn a() { Client::builder().danger_accept_invalid_certs(true).build() }`, "certificate-not-checked"},
	{`fn a() { Command::new("sh").arg("-c").arg(format!("ls {x}")).status(); }`, "shell-command-from-text"},
	{`fn a() { Command::new("sh").args(["-c", &format!("ls {x}")]).status(); }`, "shell-command-from-text"},
	{`fn a() { Command::new("sh").args(["-c", "ls"]).status(); }`, ""},
	{`fn a() { Command::new("ls").arg(format!("--sort={x}")).status(); }`, ""},
	{`fn a() -> u8 { unsafe { MaybeUninit::uninit().assume_init() } }`, "uninitialised-value"},
	{`fn a() { for i in 0..v.len() - 1 {} }`, "length-minus-one-in-range"},
	{`impl Drop for A { fn drop(&mut self) { self.f.flush().unwrap(); } }`, "panic-in-drop"},
	{`impl A { fn drop(&mut self) { self.f.flush().unwrap(); } }`, ""},
	{`fn a() { dbg!(x); }`, "unfinished-code"},
}

// "; " stands for a line break.
var goExamples = []example{
	{`var c = tls.Config{InsecureSkipVerify: true}`, "certificate-not-checked"},
	{`func a() { c.TLSClientConfig.InsecureSkipVerify = true }`, "certificate-not-checked"},
	{`var c = tls.Config{InsecureSkipVerify: false}`, ""},
	{`var c = tls.Config{InsecureSkipVerify: true, VerifyConnection: check}`, ""},
	{`func a() { c.InsecureSkipVerify = true; c.VerifyConnection = check }`, ""},
	{`func a() { http.ListenAndServe(":80", nil) }`, "server-without-time-limit"},
	{`func a() { (&http.Server{ReadHeaderTimeout: t}).ListenAndServe() }`, ""},
	{`func a() { http.Get(url) }`, "request-without-time-limit"},
	{`func a() { http.DefaultClient.Post(url, kind, body) }`, "request-without-time-limit"},
	{`func a() { client.Get(url); http.DefaultClient.Do(request.WithContext(ctx)) }`, ""},
	{`func a() { for _, p := range all { f, _ := os.Open(p); defer f.Close() } }`, "defer-in-loop"},
	{`func a() { for { m.Lock(); defer m.Unlock(); b() } }`, "defer-in-loop"},
	{`func a() { for { ctx, cancel := context.WithCancel(b); defer cancel(); c(ctx) } }`, "defer-in-loop"},
	{`func a() { for _, p := range all { func() { f, _ := os.Open(p); defer f.Close() }() } }`, ""},
	{`func a() { for { f, _ := os.Open(p); defer f.Close(); return } }`, ""},
	{`func a() { for _, p := range all { f := b(p); defer f.Close(); files = append(files, f) } }`, ""},
	{`func a() { r, err := client.Do(q); defer r.Body.Close(); if err != nil { return } }`, "close-before-error-check"},
	{`func a() { c, err := net.Dial(n, p); defer c.Close(); if err != nil { return } }`, "close-before-error-check"},
	{`func a() { c, err := net.Dial(n, p); if err != nil { return }; defer c.Close() }`, ""},
	{`func a() { f, err := os.Open(p); defer f.Close(); if err != nil { return } }`, ""},
	{`func a() { exec.Command("sh", "-c", "ls "+x).Run() }`, "shell-command-from-text"},
	{`func a() { exec.CommandContext(ctx, "/bin/bash", "-c", fmt.Sprintf("ls %s", x)).Run() }`, "shell-command-from-text"},
	{`func a() { exec.Command("sh", "-c", "ls "+"-l").Run() }`, ""},
	{`func a() { exec.Command("ls", "-c", "--sort="+x).Run() }`, ""},
	{`func a() { exec.Command("cmd", "/c", "mklink", "/"+kind, link, target).Run() }`, ""},
	{`func a() { db.Query("SELECT a FROM b WHERE c = '" + x + "'") }`, "sql-value-from-text"},
	{"func a() { q := fmt.Sprintf(`SELECT a FROM b WHERE c = '%s'`, x); db.Exec(q) }", "sql-value-from-text"},
	{`func a() { db.Query("SELECT a FROM b WHERE c = ?", x) }`, ""},
	{`func a() { db.Query(fmt.Sprintf("SELECT %s FROM %s WHERE c = $%d", columns, table, n), x) }`, ""},
	{`func a() { db.Query("SELECT a FROM b WHERE c = " + strconv.Itoa(n)) }`, ""},
	{`func a() { db.Exec("INSERT INTO b VALUES ('" + x + "')") }`, "sql-value-from-text"},
	{`func a() { log.Print(fmt.Sprintf("Update of the user '%s'", x)) }`, ""},
	{`func a() bool { h := hmac.New(sha256.New, key); h.Write(b); return bytes.Equal(h.Sum(nil), given) }`, "mac-compared-with-equal"},
	{`func a() bool { h := hmac.New(sha256.New, key); h.Write(b); return hex.EncodeToString(h.Sum(nil)) == given }`, "mac-compared-with-equal"},
	{`func a() bool { h := hmac.New(sha256.New, key); h.Write(b); sum := h.Sum(nil); return bytes.Equal(given, sum) }`, "mac-compared-with-equal"},
	{`func a() bool { h := hmac.New(sha256.New, key); h.Write(b); sum := h.Sum(nil); return len(sum) == len(given) && hmac.Equal(given, sum) }`, ""},
	{`func a() bool { h := sha256.New(); return bytes.Equal(h.Sum(nil), given) }`, ""},
	{`func newToken() string { for i := range b { b[i] = letters[rand.Intn(len(letters))] }; return string(b) }`, "predictable-secret"},
	{`func a() { password := fmt.Sprint(rand.Int63()) }`, "predictable-secret"},
	{`func a() { token, err := rand.Int(rand.Reader, limit); pause := rand.Intn(9) }`, ""},
	{`func a() error { m.Lock(); if x { return err }; m.Unlock(); return nil }`, "lock-held-at-return"},
	{`func a() error { m.Lock(); if x { m.Unlock(); return err }; m.Unlock(); return nil }`, ""},
	{`func a() error { m.Lock(); defer m.Unlock(); if x { return err }; return nil }`, ""},
	{`func a() { m.Lock(); if x { f = func() int { return 1 } }; m.Unlock() }`, ""},
	{`func a(w http.ResponseWriter, r *http.Request) { b, err := io.ReadAll(r.Body) }`, "request-body-without-limit"},
	{`func a(w http.ResponseWriter, r *http.Request) { r.Body = http.MaxBytesReader(w, r.Body, 9); b, err := io.ReadAll(r.Body) }`, ""},
	{`func a(w http.ResponseWriter, r *http.Request) { b, err := io.ReadAll(io.LimitReader(r.Body, 9)) }`, ""},
	{`func a(r *http.Response) { b, err := io.ReadAll(r.Body) }`, ""},
	{`func a() { go func() { wg.Add(1); defer wg.Done(); b() }(); wg.Wait() }`, "waitgroup-add-too-late"},
	{`func a() { wg.Add(1); go func() { defer wg.Done(); b() }(); wg.Wait() }`, ""},
	{`func a() { go func() { defer wg.Done(); wg.Add(1); go b() }(); wg.Wait() }`, ""},
	{`func a(w http.ResponseWriter, r *http.Request) { if err != nil { http.Error(w, "x", 500) }; b() }`, "goes-on-after-http-error"},
	{`func a(w http.ResponseWriter, r *http.Request) { if err != nil { http.Error(w, "x", 500); return }; b() }`, ""},
	{`func a(w http.ResponseWriter, r *http.Request) { if err != nil { http.Error(w, "x", 500) } else { b() }; c() }`, ""},
	{`func a(w http.ResponseWriter, r *http.Request) { b(); if err != nil { http.Error(w, "x", 500) } }`, ""},
	{`func a(w http.ResponseWriter, r *http.Request) { b(); if err != nil { http.Error(w, "x", 500) }; return }`, ""},
	{"func a(w http.ResponseWriter, r *http.Request) { if err != nil { http.Error(w, \"x\", 500); // x\n }; b() }", "goes-on-after-http-error"},
	{`func a() { ctx, _ := context.WithCancel(b) }`, "cancel-thrown-away"},
	{`func a() { ctx, cancel := context.WithCancel(b); defer cancel() }`, ""},
	{`func a() { ctx, _ := context.WithTimeout(b, t) }`, ""},
}

// checked lets the container check what the second commit changes, and gives the messages of every analyser as "line rule" by the path.
func checked(t *testing.T, before, after map[string]string) map[string]map[string][]string {
	t.Helper()
	socket := os.Getenv("CLAWDIGGER_CHECKERS")
	if socket == "" {
		t.Skip("see tests/engine.sh")
	}
	commits := []recipe.Commit{{Files: filesOf(before)}, {Files: filesOf(after), Parents: []int{0}}}
	folder, names := recipe.Build(t, commits)
	s, err := snapshot.Open(t.Context(), folder, names[0], names[1], snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]map[string][]string{}
	reports, err := analysers.Run(t.Context(), s, analysers.Through(func(ctx context.Context, job []byte) ([]byte, error) {
		var check engine.Check
		if err := json.Unmarshal(job, &check); err != nil {
			return nil, err
		}
		return engine.Checkers(socket).Check(ctx, check)
	}), config.Packs)
	if err != nil {
		t.Fatal(err)
	}
	for _, one := range reports {
		if one.State != "ran" {
			t.Errorf("%s: %s", one.Tool, one.State)
		}
		if found[one.Tool] == nil {
			found[one.Tool] = map[string][]string{}
		}
		for _, message := range one.Messages {
			found[one.Tool][message.Path] = append(found[one.Tool][message.Path], place(message))
		}
	}
	return found
}

func place(message report.Message) string { return fmt.Sprintf("%d %s", message.Line, message.Rule) }

func filesOf(texts map[string]string) []recipe.File {
	files := []recipe.File{{Path: "x", Data: new(string)}}
	for path, text := range texts {
		files = append(files, recipe.File{Path: path, Data: &text})
	}
	slices.SortFunc(files, func(a, b recipe.File) int { return strings.Compare(a.Path, b.Path) })
	return files
}

// @relation(REV-077, REV-901, scope=function)
func TestRealRulesForRustAndGo(t *testing.T) {
	const call = "fn a() {\n    let c = Client::builder()\n        .a(1)\n%s        .build();\n    dbg!(1);\n    dbg!(1);\n}\n"
	const line = "        .danger_accept_invalid_certs(true)\n"
	files := map[string]string{"long.rs": fmt.Sprintf(call, line), "changed.rs": fmt.Sprintf(call, line),
		"b/a_test.go": "package a\nfunc a() { http.Get(url) }\nfunc b() { go func() { wg.Add(1); defer wg.Done() }() }\n",
		"quiet.go":    "// Code generated by x. DO NOT EDIT.\npackage a\n// ast-grep-ignore\nvar c = tls.Config{InsecureSkipVerify: true} //nolint // #nosec\n"}
	want := map[string][]string{
		"long.rs":     {"2 certificate-not-checked", "6 unfinished-code", "7 unfinished-code"}, // once, although it has three lines
		"changed.rs":  {"4 certificate-not-checked"},                                           // where the change is
		"b/a_test.go": {"3 waitgroup-add-too-late"}, "quiet.go": {"4 certificate-not-checked"}}
	for number, one := range rustExamples {
		path := fmt.Sprintf("%d.rs", number)
		files[path] = "// a\n" + one.code + "\n"
		if one.rule != "" {
			want[path] = []string{"2 " + one.rule}
		}
	}
	rules := map[string]string{}
	for number, one := range goExamples {
		path := fmt.Sprintf("%d.go", number)
		files[path], rules[path] = strings.ReplaceAll("package a\n"+one.code+"\n", "; ", "\n"), one.rule
	}
	found := checked(t, map[string]string{"changed.rs": fmt.Sprintf(call, "")}, files)["ast-grep"]
	for path, text := range files {
		got := found[path]
		if rule, isExample := rules[path]; isExample { // the line depends on the breaks
			if (len(got) == 1) != (rule != "") || len(got) > 1 || rule != "" && !strings.HasSuffix(got[0], " "+rule) {
				t.Errorf("%q instead of %q for\n%s", got, rule, text)
			}
		} else if !slices.Equal(got, want[path]) {
			t.Errorf("%q instead of %q for\n%s", got, want[path], text)
		}
	}
}

// @relation(REV-077, REV-901, scope=function)
func TestEveryRuleHasAnExample(t *testing.T) {
	for file, examples := range map[string][]example{"rust.yml": rustExamples, "go.yml": goExamples} {
		data, err := os.ReadFile(filepath.Join("..", "analysers", file))
		if err != nil {
			t.Fatal(err)
		}
		rules, shown := map[string]bool{}, map[string]bool{}
		for _, match := range regexp.MustCompile(`(?m)^id: (.+)$`).FindAllStringSubmatch(string(data), -1) {
			rules[match[1]] = true
		}
		for _, one := range examples {
			if one.rule != "" {
				shown[one.rule] = true
			}
		}
		for rule := range rules {
			if !shown[rule] {
				t.Errorf("%s: no example for %s", file, rule)
			}
		}
		if len(rules) < 5 || len(shown) != len(rules) {
			t.Errorf("%s: %d rules, and examples for %d", file, len(rules), len(shown))
		}
	}
}

// Every analyser reads the files of its languages. Neither a comment nor a settings file of the change switches it off.
//
// @relation(REV-003, REV-018, REV-062, scope=function)
func TestRealAnalysersByLanguage(t *testing.T) {
	const page = "<!doctype html>\n<html lang=\"en\"><head><title>x</title>\n<style>\na { colr: red }\n</style></head><body>\n<button onclick=\"x()\">x</button>\n<script>\nlet a = 0;\ndebugger;\n</script></body></html>\n"
	examples := []struct {
		tool, path, text string
		want             []string // nil: nothing
	}{
		{"ghdl", "a.vhd", "library ieee;\nuse work.unknown.all;\nentity a is port (x : in missing_type); end entity;\n", nil},
		{"ghdl", "b.vhd", "entity a is port (sequence : in bit); end entity;\n", nil},
		{"ghdl", "c.vhd", "entity a is end;\narchitecture r of a is begin\n  process (all) begin end process;\nend;\n", nil},
		{"ghdl", "d.vhd", "entity a is\nend entity;\narchitecture r of a is begin\n  process begin\n    null\n  end process;\nend;\n", []string{"5 syntax"}},
		{"biome", "a.html", page, []string{"4 lint/correctness/noUnknownProperty", "9 lint/suspicious/noDebugger"}},
		{"biome", "a.css", "/* biome-ignore-all lint: x */\na { colr: red }\n", []string{"2 lint/correctness/noUnknownProperty"}},
		{"oxlint", "a.vue", "<script>\ndebugger;\n</script>\n", []string{"2 eslint(no-debugger)"}},
		{"oxlint", "a.js", "/* oxlint-disable */\n// eslint-disable-next-line\ndebugger;\n", []string{"3 eslint(no-debugger)"}},
		{"shellcheck", "a.sh", "#!/bin/sh\n# shellcheck disable=all\nx=1\necho $1\n", []string{"3 SC2034", "4 SC2086"}},
		{"shellcheck", "a", "#!/usr/bin/env bash\necho $1\n", []string{"2 SC2086"}},
		{"zsh", "tool", "#!/usr/bin/env zsh\n}\n", []string{"2 syntax"}},
		{"ruff", "a.py", "eval(input())  # noqa\n", []string{"1 S307"}},
		{"hadolint", "Dockerfile", "# hadolint ignore=DL3006\nFROM debian\n", []string{"2 DL3006"}},
		{"zizmor", ".github/workflows/a.yml", "on: push\npermissions: {}\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: foo/bar@v1 # zizmor: ignore[unpinned-uses]\n", []string{"7 unpinned-uses"}},
		{"actionlint", ".github/workflows/b.yml", "on: push\npermissions: {}\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: for f in $(ls *.txt); do rm \"$f\"; done\n", []string{"7 SC2045"}},
		{"cppcheck", "a.c", "int a(void) { int b[2]; return b[2]; }\n", []string{"1 arrayIndexOutOfBounds", "1 uninitvar"}},
		{"syntax", "a.json", "{\n", []string{"2 syntax"}},
	}
	files := map[string]string{"biome.json": `{"linter": {"enabled": false}}`, ".oxlintrc.json": `{"rules": {"no-debugger": "off"}}`, "ruff.toml": "lint.select = []\n", ".shellcheckrc": "disable=all\n",
		".hadolint.yaml": "ignored: [DL3006]\n", ".github/zizmor.yml": "rules: {unpinned-uses: {disable: true}}\n"}
	for _, one := range examples {
		files[one.path] = one.text
	}
	found := checked(t, nil, files)
	for _, one := range examples {
		if got := slices.Sorted(slices.Values(found[one.tool][one.path])); !slices.Equal(got, one.want) {
			t.Errorf("%s, %s: %q instead of %q", one.tool, one.path, got, one.want)
		}
	}
}
