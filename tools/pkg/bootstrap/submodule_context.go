package bootstrap

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// parseLocalRepositoryEnvironment accepts actual Git --local-env-vars protocol DATA.
// It does not approve a selected Git/version/wrapper. Native submodule preparation
// semantics must be source-established for the actual selected caller independently.
//
// Example: malformed/duplicate variable metadata cannot silently sanitize another key.
func parseLocalRepositoryEnvironment(data []byte) (map[string]struct{},error) {
	if len(data) == 0 || data[len(data)-1] != '\n' { return nil,errors.New("native Git local-env list lacks complete newline framing") }
	local := make(map[string]struct{})
	for _, raw := range bytes.Split(data[:len(data)-1],[]byte{'\n'}) {
		if !bytes.HasPrefix(raw,[]byte("GIT_")) || len(raw) == 4 { return nil,errors.New("invalid native Git local environment name") }
		for _, value := range raw {
			if value != '_' && (value < 'A' || value > 'Z') && (value < '0' || value > '9') { return nil,errors.New("invalid native Git local environment byte") }
		}
		name := string(raw)
		if _, duplicate := local[name]; duplicate { return nil,errors.New("duplicate native Git local environment name") }
		local[name] = struct{}{}
	}
	for _, required := range []string{"GIT_DIR","GIT_INDEX_FILE"} {
		if _, present := local[required]; !present { return nil,fmt.Errorf("native Git local environment omits %s",required) }
	}
	return local,nil
}

// nativeSubmoduleEnvironment performs Git's EXPLICIT native submodule transition,
// not unchanged caller env or generic git -C semantics. prepare_submodule_repo_env
// uses sanitize_repo_env except CONFIG_DATA/CONFIG_COUNT, then GIT_DIR=.git.
// Local variable names come from the actual selected Git; survivor order/duplicates
// and both config channels including their KEY_n/VALUE_n entries remain intact.
//
// Example: strip ALL parent alternate-index occurrences, never simply append default.
func nativeSubmoduleEnvironment(environment []string,local map[string]struct{}) []string {
	result := make([]string,1,len(environment)+1)
	result[0] = "GIT_DIR=.git"
	for _, value := range environment {
		name, _, _ := strings.Cut(value,"=")
		if name != "GIT_CONFIG_PARAMETERS" && name != "GIT_CONFIG_COUNT" {
			if _, remove := local[name]; remove { continue }
		}
		result = append(result,value)
	}
	return result
}

// openSubmoduleDirectory reuses the SAME canonical recovery-aware link resolver.
// Every actual ancestor is checked before child lookup; no payload enumeration or
// duplicate recovery policy. Trailing /. REQUIRES an actual directory endpoint.
// Ownership transfers only the final held child; all intermediate handles close.
//
// Example: retained recovery aliases fail before any descendant Git/cwd inspection.
func openSubmoduleDirectory(source *os.Root,path string) (child *os.Root,result error) {
	if path == "" || !filepath.IsLocal(path) { return nil,errors.New("submodule path is not contained relative input") }
	identity, err := source.Stat(".")
	if err != nil { return nil,err }
	resolver := snapshotLinkResolver{directories:[]snapshotLinkDirectory{{root:source,identity:identity}}}
	// Release actual intermediates and any failed transferred endpoint, never source.
	defer func() {
		resolver.close(&result)
		if result != nil && child != nil { result = errors.Join(result,child.Close()); child = nil }
	}()
	if err := resolver.resolve(path+string(filepath.Separator)+"."); err != nil { return nil,err }
	last := len(resolver.directories)-1
	if last == 0 { return nil,errors.New("submodule resolves to parent repository root") }
	child = resolver.directories[last].root
	resolver.directories = resolver.directories[:last]
	return child,nil
}

// captureNativeSubmoduleCaller pins the ACTUAL initialized original child cwd.
// It preserves the selected parent tool and borrowed descriptor layout while using
// the explicit native child environment transition. It never changes process cwd,
// guesses .git/index, resolves a new PATH tool or treats absent .git as empty success.
//
// Example: a .git pointer is interpreted by actual selected Git, not another parser.
func captureNativeSubmoduleCaller(
	parent *ParentIndexCapture,
	source *os.Root,
	path string,
	local map[string]struct{},
) (_ *NativeCaller,result error) {
	if err := parent.Validate(); err != nil { return nil,err }
	if _, err := source.Lstat(".git"); err != nil { return nil,fmt.Errorf("submodule %q requires initialized local Git metadata: %w",path,err) }
	directory, err := source.Open(".")
	if err != nil { return nil,err }
	defer releaseFailedNativeCapture(directory,&result)
	identity, err := directory.Stat()
	if err != nil { return nil,err }
	// Preserve kernel alias interpretation; lexical Join before EvalSymlinks is wrong.
	physical, err := filepath.EvalSymlinks(string(parent.git.WorkTreeRoot)+string(filepath.Separator)+path)
	if err != nil { return nil,err }
	named, err := os.Stat(physical)
	if err != nil { return nil,err }
	if !named.IsDir() || !os.SameFile(identity,named) { return nil,errors.New("submodule original cwd differs from held source directory") }
	original := parent.command.Caller
	original.mu.Lock()
	defer original.mu.Unlock()
	if original.directory == nil { return nil,errors.New("submodule parent native caller closed") }
	return &NativeCaller{directory:directory,physicalCWD:physical,environment:nativeSubmoduleEnvironment(original.environment,local),program:original.program,programIdentity:original.programIdentity},nil
}
