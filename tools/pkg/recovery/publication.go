package recovery

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// ignoreName is local to one exclusively created recovery directory.
	//
	// Example: no repository-wide pattern hides similarly named ordinary directories.
	ignoreName = ".gitignore"
	// ownedIgnoreContent hides only this owned subtree from ordinary Git discovery.
	//
	// Example: sequential git ls-files --others --exclude-standard and git add -A omit payload.
	ownedIgnoreContent = "*\n"
	// manifestVersion requires both immutable intent and local publication protection.
	//
	// Example: an old or incomplete claim cannot silently waive its ignore invariant.
	manifestVersion = 2
)

// PublicationMode identifies the caller's selected publication coordination contract.
//
// Example: generic standalone generation does not require a Git executable.
type PublicationMode int

const (
	// StandalonePublication carries no promise concerning any selected Git index.
	// It does not certify that no Git repository or external index exists.
	//
	// Example: an ordinary library caller explicitly owns its output lifecycle.
	StandalonePublication PublicationMode = iota + 1
	// SelectedIndexPublication binds allocation to a caller-coordinated selected index.
	//
	// Example: a Git-aware checker excludes concurrent selected-index writers until Declare returns.
	SelectedIndexPublication
)

// PublicationEvidence describes caller-established context without granting authority.
// Evidence text records the real owner/resolver/exclusion basis; nonempty text alone
// cannot establish it. The caller must actually honor the contract it records.
//
// Example: an owned isolated index copy records why its snapshot cannot change during allocation.
type PublicationEvidence struct {
	Mode PublicationMode
	Root string
	IndexDigest [32]byte
	Basis string
}

// validate rejects structurally ambiguous publication claims, not their provenance.
//
// Example: a selected index cannot be described without its exact fingerprint.
func (p PublicationEvidence) validate() error {
	if !filepath.IsAbs(p.Root) || p.Basis == "" { return errors.New("explicit publication root and caller-established context required") }
	switch p.Mode {
	case StandalonePublication:
		if p.IndexDigest != ([32]byte{}) { return errors.New("standalone context cannot claim an index fingerprint") }
	case SelectedIndexPublication:
		if p.IndexDigest == ([32]byte{}) { return errors.New("selected-index context requires its fingerprint") }
	default:
		return errors.New("unknown publication context")
	}
	return nil
}

// PublicationScope owns a copied byte-exact path inventory and descriptive context.
// It authorizes neither output ownership nor Git discovery. Selected-index callers
// establish the actual writer-exclusion boundary before collecting this snapshot and
// keep it through directory allocation and durable ignore installation (Declare return).
// A frozen verification snapshot alone is not proof about an independently mutable index.
//
// Example: each cooperating Git-aware producer passes its actual selected-index scope.
type PublicationScope struct {
	evidence PublicationEvidence
	tracked []string
}

// Standalone explicitly selects operation without selected-index coordination.
// This is NOT inferred Git absence or a promise against Git publication. Git-aware
// callers must instead pass SelectedIndex with their actual selected-index boundary.
// It adds no Git dependency to ordinary library callers or outside-Git output.
//
// Example: an owner-controlled non-Git generator describes its actual output context.
func Standalone(
	root string,
	contextEvidence string,
) (*PublicationScope, error) {
	absolute, err := filepath.Abs(root)
	if err != nil { return nil, err }
	p := PublicationEvidence{Mode:StandalonePublication, Root:absolute, Basis:contextEvidence}
	if err := p.validate(); err != nil { return nil, err }
	return &PublicationScope{evidence:p}, nil
}

// SelectedIndex copies raw NUL-delimited tracked paths from the actual selected index.
// Include tracked-deleted and all conflict-stage paths; do not use filesystem presence,
// quoted names, Unicode normalization, or an unrelated frozen index as a substitute.
// Caller-established isolation must cover snapshot collection through Declare return.
// No lock, index mutation, unstage, or Git subprocess is performed here.
//
// Example: a caller holding its selected writer boundary supplies git ls-files -z bytes.
func SelectedIndex(
	root string,
	nulTrackedPaths []byte,
	indexDigest [32]byte,
	isolationEvidence string,
) (*PublicationScope, error) {
	absolute, err := filepath.Abs(root)
	if err != nil { return nil, err }
	p := PublicationEvidence{Mode:SelectedIndexPublication, Root:absolute, IndexDigest:indexDigest, Basis:isolationEvidence}
	if err := p.validate(); err != nil { return nil, err }
	if len(nulTrackedPaths)>0 && nulTrackedPaths[len(nulTrackedPaths)-1]!=0 { return nil, errors.New("tracked path inventory must be NUL terminated") }
	var paths []string
	if len(nulTrackedPaths)>0 { paths = strings.Split(string(nulTrackedPaths[:len(nulTrackedPaths)-1]), "\x00") }
	for _, path := range paths {
		if path=="" || strings.HasPrefix(path,"/") || strings.HasSuffix(path,"/") { return nil, errors.New("invalid tracked index path") }
		for _, component := range strings.Split(path,"/") {
			if component=="" || component=="." || component==".." { return nil, errors.New("invalid tracked index component") }
		}
	}
	sort.Strings(paths)
	return &PublicationScope{evidence:p,tracked:paths},nil
}

// relativeParent binds requested allocation to the caller's explicit output namespace.
//
// Example: a selected index for one worktree never silently governs another output root.
func (p *PublicationScope) relativeParent(parent string) (string,error) {
	if p==nil { return "",errors.New("publication scope required; no implicit standalone context") }
	if err:=p.evidence.validate(); err!=nil { return "",err }
	absolute,err:=filepath.Abs(parent)
	if err!=nil { return "",err }
	relative,err:=filepath.Rel(p.evidence.Root,absolute)
	if err!=nil { return "",err }
	if !filepath.IsLocal(relative) { return "",errors.New("output parent outside publication scope") }
	return filepath.ToSlash(relative),nil
}

// allows excludes exact or descendant tracked paths before a fresh slot is created.
// Sorted byte strings give logarithmic lookup without copying the tracked inventory
// per output. Case folding and Unicode conversion would corrupt Git's path identity.
//
// Example: a tracked-deleted child rejects a candidate even when no directory exists.
func (p *PublicationScope) allows(
	parent string,
	name string,
) (bool,error) {
	relative,err:=p.relativeParent(parent)
	if err!=nil { return false,err }
	prefix:=name
	if relative!="." { prefix=relative+"/"+name }
	if p.evidence.Mode==StandalonePublication { return true,nil }
	position:=sort.SearchStrings(p.tracked,prefix)
	if position<len(p.tracked) && p.tracked[position]==prefix { return false,nil }
	descendant:=prefix+"/"
	position=sort.SearchStrings(p.tracked,descendant)
	return position==len(p.tracked) || !strings.HasPrefix(p.tracked[position],descendant),nil
}

// controlIdentity records an owned marker inode without opening special-file behavior.
//
// Example: same-content replacement of a live declaration does not become owned custody.
func controlIdentity(
	dir *os.File,
	name string,
) (os.FileInfo,error) {
	entry,err:=pinEntry(dir,name)
	if err!=nil { return nil,err }
	identity,statErr:=entry.Stat()
	return identity,errors.Join(statErr,entry.Close())
}

// checkControls rejects missing, changed, nonregular, or replaced owned control files.
// It never repairs unknown bytes. Local ignore is not protection against force-add,
// git clean -x, another independently selected index, or uncoordinated enumeration.
//
// Example: a modified ignore stops capture/publication while every artifact is preserved.
func (c *Custody) checkControls() error {
	for _, name:=range []string{ignoreName,declarationName} {
		f,err:=openRegular(c.directory,name)
		if err!=nil { return errors.Join(ErrConflict,fmt.Errorf("owned control %s: %w",name,err)) }
		identity,statErr:=f.Stat()
		data,readErr:=io.ReadAll(io.LimitReader(f,65537))
		closeErr:=f.Close()
		if err:=errors.Join(statErr,readErr,closeErr); err!=nil { return err }
		expected:=c.declarationIdentity
		matches:=sha256.Sum256(data)==c.declarationDigest
		if name==ignoreName { expected=c.ignoreIdentity; matches=bytes.Equal(data,[]byte(ownedIgnoreContent)) }
		if !os.SameFile(expected,identity) || !matches { return errors.Join(ErrConflict,fmt.Errorf("owned control %s changed; preserving all custody",name)) }
	}
	actual,err:=controlIdentity(c.directory,"journal")
	expected,statErr:=c.journal.Stat()
	if err!=nil || statErr!=nil || !actual.Mode().IsRegular() || !os.SameFile(actual,expected) {
		return errors.Join(ErrConflict,errors.New("owned journal binding changed; preserving all custody"),err,statErr)
	}
	return nil
}

// validatePublication binds descriptive owner consent to its parent and selected context.
// It verifies exact binding only; actual consent and index exclusion remain the caller's responsibility.
//
// Example: a reviewed adoption cannot cross output parents or borrow another index fingerprint.
func (d Declaration) validatePublication(
	context PublicationEvidence,
	parent string,
) error {
	a:=d.Approval
	if a==nil { return nil }
	if a.Parent!=parent { return errors.Join(ErrOwner,errors.New("approval is bound to another output parent")) }
	switch context.Mode {
	case StandalonePublication:
		if a.Index.Kind!=NoSelectedIndex { return errors.Join(ErrOwner,errors.New("index-bound approval requires its selected context")) }
	case SelectedIndexPublication:
		if a.Index.Kind!=ExactIndex || a.Index.Digest!=context.IndexDigest { return errors.Join(ErrOwner,errors.New("approval does not bind actual selected index")) }
	default:
		return errors.New("unknown publication context")
	}
	return nil
}
