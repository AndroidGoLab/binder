package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

// Native metadata framing uses an unknown second Go env key to avoid single-key
// toolchain-selection exemptions while retaining byte-faithful one-value output.
// The replacement template emits native strings through %s, not JSON UTF8 repair.
//
// Example: local replacement directories containing byte0xff remain exact.
const (
	nativeGoEmptyField = "BINDER_C6_NATIVE_EMPTY_FIELD"
	NativeReplacementTemplate = `{{printf "%s%c" .Path 0}}{{if .Replace}}{{printf "%s%c%s%c%s%c" .Replace.Path 0 .Replace.Version 0 .Replace.Dir 0}}{{else}}{{printf "%c%c%c" 0 0 0}}{{end}}`
)

// EffectiveNativeGo is actual query data, never approval of a future wrapper build.
//
// Example: source-established direct Go policy still needs actual invocation binding.
type EffectiveNativeGo struct {
	GOFLAGS string
	GO111MODULE string
	GOWORK string
	GOMOD string
	GOVERSION string
	GOROOT string
	GOTOOLDIR string
	GOTOOLCHAIN string
	GOENV string
	GOCACHE string
	GOMODCACHE string
}

// decodeNativeGoField removes exactly the value and known-empty-key newlines.
//
// Example: embedded/trailing value newlines and nonUTF8 bytes are not stripped.
func decodeNativeGoField(data []byte) (string, error) {
	if !bytes.HasSuffix(data, []byte{'\n', '\n'}) { return "", errors.New("native Go field lacks two-field framing") }
	return string(data[:len(data)-2]), nil
}

// ReadEffectiveNativeGo queries the real selected caller with original native inputs.
// Each two-key query takes normal toolchain selection, unlike exempt one-key env.
// No cross-query atomic GOENV epoch/future execution identity is inferred; the
// owning launch boundary must retain config/toolchain/invocation consistency.
//
// Example: persisted/GOROOT overlay is refused immediately after actual GOFLAGS.
func ReadEffectiveNativeGo(
	ctx context.Context,
	command NativeGoCommand,
) (EffectiveNativeGo, error) {
	var result EffectiveNativeGo
	fields := []struct { name string; value *string }{
		{"GOFLAGS", &result.GOFLAGS}, {"GO111MODULE", &result.GO111MODULE},
		{"GOWORK", &result.GOWORK}, {"GOMOD", &result.GOMOD},
		{"GOVERSION", &result.GOVERSION}, {"GOROOT", &result.GOROOT},
		{"GOTOOLDIR", &result.GOTOOLDIR}, {"GOTOOLCHAIN", &result.GOTOOLCHAIN},
		{"GOENV", &result.GOENV}, {"GOCACHE", &result.GOCACHE}, {"GOMODCACHE", &result.GOMODCACHE},
	}
	for _, field := range fields {
		data, err := command.Output(ctx, "env", field.name, nativeGoEmptyField)
		if err != nil { return result, fmt.Errorf("native Go env %s: %w", field.name, err) }
		*field.value, err = decodeNativeGoField(data)
		if err != nil { return result, fmt.Errorf("native Go env %s: %w", field.name, err) }
		if field.name == "GOFLAGS" {
			if err := ValidateNativeGoFlags(result.GOFLAGS); err != nil { return result, err }
		}
	}
	return result, nil
}

// ValidateNativeGoFlags uses the existing canonical Go quoted-field parser.
// It preserves benign native flags rather than creating a closed flag catalog.
// This examines actual supplied GOFLAGS, NOT unseen future wrapper-injected argv.
//
// Example: double-dash overlay is refused while quoted tags/toolexec remain intact.
func ValidateNativeGoFlags(flags string) error {
	fields, err := splitGoFlags(flags)
	if err != nil { return err }
	for _, field := range fields {
		if !strings.HasPrefix(field, "-") || field == "-" || field == "--" || strings.HasPrefix(field, "---") || strings.HasPrefix(field, "-=") || strings.HasPrefix(field, "--=") { return fmt.Errorf("invalid native GOFLAGS field %q", field) }
		name := strings.TrimPrefix(field, "-")
		name = strings.TrimPrefix(name, "-")
		name, _, _ = strings.Cut(name, "=")
		switch name {
		case "C", "overlay", "modfile":
			return fmt.Errorf("effective native flag -%s requires unsupported source routing", name)
		}
	}
	return nil
}

// splitGoFlags matches Go's cmd/internal/quoted.Split grammar for GOFLAGS.
//
// Example: '-tags=one two' is one field, with no shell escape processing.
func splitGoFlags(flags string) ([]string, error) {
	const fieldSpace = " \t\n\r"
	var fields []string
	for {
		flags = strings.TrimLeft(flags, fieldSpace)
		if flags == "" {
			return fields, nil
		}
		switch quote := flags[0]; quote {
		case '\'', '"':
			end := strings.IndexByte(flags[1:], quote)
			if end < 0 {
				return nil, fmt.Errorf("unterminated %c string", quote)
			}
			fields = append(fields, flags[1:end+1])
			flags = flags[end+2:]
		default:
			end := strings.IndexAny(flags, fieldSpace)
			if end < 0 {
				return append(fields, flags), nil
			}
			fields = append(fields, flags[:end])
			flags = flags[end:]
		}
	}
}

// ValidateNativeModuleContext binds active metadata to the actual retained module.
// Active workspace needs its real isolated mapping; it is not forced off silently.
// Missing/inactive/mismatched module fails before project compilation.
//
// Example: another spelling of the same actual go.mod inode is accepted.
func ValidateNativeModuleContext(
	metadata EffectiveNativeGo,
	source *os.Root,
) error {
	if source == nil { return errors.New("native module gate requires actual source root") }
	if metadata.GOWORK != "" && metadata.GOWORK != "off" { return errors.New("active workspace requires actual isolated source mapping") }
	if metadata.GOMOD == "" || metadata.GOMOD == os.DevNull { return errors.New("native caller has no active snapshot module") }
	expected, err := source.Stat("go.mod")
	if err != nil { return err }
	actual, err := os.Stat(metadata.GOMOD)
	if err != nil { return err }
	if !actual.Mode().IsRegular() || !os.SameFile(expected, actual) { return errors.New("effective module differs from held source module") }
	return nil
}

// ReadNativeReplacements queries module metadata ONLY in the already copied tree.
// Native -mod=mod may update that private go.mod/sum; no original metadata query
// is used for module graph loading. No project package compilation is requested.
// The owning caller must actually bind command cwd to that private tree first.
//
// Example: Go itself resolves escaped/raw local paths; no JSON/parser substitute.
func ReadNativeReplacements(
	ctx context.Context,
	command NativeGoCommand,
	snapshot *os.Root,
) error {
	if command.Caller == nil || snapshot == nil { return errors.New("replacement query requires actual private context") }
	command.Caller.mu.Lock()
	if command.Caller.directory == nil { command.Caller.mu.Unlock(); return errors.New("replacement caller is closed") }
	cwd, err := command.Caller.directory.Stat()
	command.Caller.mu.Unlock()
	if err != nil { return err }
	rootPath, err := filepath.Abs(snapshot.Name())
	if err != nil { return err }
	rootPath, err = filepath.EvalSymlinks(rootPath)
	if err != nil { return err }
	relative, err := filepath.Rel(rootPath, command.Caller.PhysicalCWD())
	if err != nil || !filepath.IsLocal(relative) { return errors.New("replacement query cwd is outside copied root") }
	observed, err := snapshot.OpenRoot(relative)
	if err != nil { return err }
	bound, statErr := observed.Stat(".")
	if err := errors.Join(statErr, observed.Close()); err != nil { return err }
	if !os.SameFile(cwd, bound) { return errors.New("replacement query cwd differs from held copied directory") }
	data, err := command.Output(ctx, "list", "-m", "-f", NativeReplacementTemplate, "all")
	if err != nil { return fmt.Errorf("native copied module graph: %w", err) }
	return ValidateNativeReplacements(snapshot, data)
}

// ValidateNativeReplacements consumes native raw module/replace/version/Dir records.
// Local paths must resolve inside the actual copied root, with canonical recovery
// admission before use. Versioned/cache replacements are not misclassified local.
//
// Example: external/live-root/symlink/prefix escapes fail without rewriting source.
func ValidateNativeReplacements(
	snapshot *os.Root,
	data []byte,
) error {
	if snapshot == nil { return errors.New("replacement validation requires held copied root") }
	rootPath, err := filepath.Abs(snapshot.Name())
	if err != nil { return err }
	rootPath, err = filepath.EvalSymlinks(rootPath)
	if err != nil { return err }
	held, err := snapshot.Stat(".")
	if err != nil { return err }
	named, err := os.Stat(rootPath)
	if err != nil { return err }
	if !os.SameFile(held, named) { return errors.New("copied root naming differs from held replacement root") }
	for len(data) != 0 {
		var fields [4][]byte
		for index := range fields {
			field, rest, found := bytes.Cut(data, []byte{0})
			if !found { return errors.New("truncated native replacement record") }
			fields[index], data = field, rest
		}
		if len(data) == 0 || data[0] != '\n' { return errors.New("native replacement record lacks framing newline") }
		data = data[1:]
		if len(fields[0]) == 0 { return errors.New("native replacement record lacks module path") }
		if len(fields[1]) == 0 || len(fields[2]) != 0 { continue }
		directory := string(fields[3])
		if !filepath.IsAbs(directory) { return errors.New("native local replacement lacks absolute resolved directory") }
		directory, err = filepath.EvalSymlinks(directory)
		if err != nil { return fmt.Errorf("local replacement %q: %w", fields[0], err) }
		relative, err := filepath.Rel(rootPath, directory)
		if err != nil || !filepath.IsLocal(relative) { return fmt.Errorf("local replacement %q resolves outside copied root", fields[0]) }
		resolver := snapshotCopy{source:snapshot}
		if err := resolver.checkLinkTarget("module.go", relative); err != nil { return fmt.Errorf("local replacement %q: %w", fields[0], err) }
		child, err := snapshot.OpenRoot(relative)
		if err != nil { return err }
		if err := child.Close(); err != nil { return err }
	}
	return nil
}

// ResolveNativeBuildCache preserves nonempty caller selection without alteration.
// Empty/absent uses selected Go with actual account HOME ONLY for that query;
// generation's original environment remains unchanged. Native helper/cache/network
// effects still require admission; the result is not a temporary cache substitute.
//
// Example: GOCACHE=off is retained instead of silently changed to scratch.
func ResolveNativeBuildCache(
	ctx context.Context,
	command NativeGoCommand,
) (string, error) {
	if command.Caller == nil { return "", errors.New("cache query requires actual native caller") }
	environment := command.Caller.Environment()
	for _, value := range environment {
		if strings.HasPrefix(value, "GOCACHE=") {
			if selected := strings.TrimPrefix(value, "GOCACHE="); selected != "" { return selected, nil }
			break
		}
	}
	account, err := user.Current()
	if err != nil { return "", err }
	if !filepath.IsAbs(account.HomeDir) { return "", errors.New("account HOME is not absolute") }
	replaced := false
	for index, value := range environment {
		if strings.HasPrefix(value, "HOME=") { environment[index] = "HOME="+account.HomeDir; replaced = true; break }
	}
	if !replaced { environment = append(environment, "HOME="+account.HomeDir) }
	data, err := command.OutputEnvironment(ctx, environment, "env", "GOCACHE", nativeGoEmptyField)
	if err != nil { return "", err }
	cache, err := decodeNativeGoField(data)
	if err != nil { return "", err }
	if cache != "off" && !filepath.IsAbs(cache) { return "", errors.New("native global cache is not absolute") }
	return cache, nil
}

