package recovery

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// approvalWire preserves an approved path's raw filesystem bytes using JSON base64.
//
// Example: a non-UTF-8 filename cannot be normalized into another approved name.
type approvalWire struct {
	Owner string
	Producer Producer
	Path []byte
	Parent []byte
	Action Action
	Preimage [32]byte
	Index IndexEvidence
}

// declarationWire separates filesystem byte identities from Unicode JSON text.
//
// Example: ordinary Go callers still use string paths while durable claims round-trip bytes.
type declarationWire struct {
	Producer Producer
	Path []byte
	Action Action
	Preimage *[32]byte
	Approval *approvalWire
}

// MarshalJSON encodes every authoritative output-path occurrence as raw bytes.
//
// Example: Path is base64 in the durable declaration, not lossy replacement characters.
func (d Declaration) MarshalJSON() ([]byte,error) {
	wire:=declarationWire{Producer:d.Producer,Path:[]byte(d.Path),Action:d.Action,Preimage:d.Preimage}
	if a:=d.Approval; a!=nil { wire.Approval=&approvalWire{Owner:a.Owner,Producer:a.Producer,Path:[]byte(a.Path),Parent:[]byte(a.Parent),Action:a.Action,Preimage:a.Preimage,Index:a.Index} }
	return json.Marshal(wire)
}

// UnmarshalJSON restores byte-exact output paths without granting live authority.
//
// Example: read-only inspection validates approval against the same raw basename.
func (d *Declaration) UnmarshalJSON(data []byte) error {
	var wire declarationWire
	if err:=decodeWire(data,&wire); err!=nil { return err }
	result:=Declaration{Producer:wire.Producer,Path:string(wire.Path),Action:wire.Action,Preimage:wire.Preimage}
	if a:=wire.Approval; a!=nil { result.Approval=&OwnerApproval{Owner:a.Owner,Producer:a.Producer,Path:string(a.Path),Parent:string(a.Parent),Action:a.Action,Preimage:a.Preimage,Index:a.Index} }
	*d=result
	return nil
}

// publicationWire preserves the caller's root pathname independently of JSON text.
//
// Example: inspection cannot silently report a different non-UTF-8 scope root.
type publicationWire struct {
	Mode PublicationMode
	Root []byte
	IndexDigest [32]byte
	Basis string
}

// MarshalJSON persists publication evidence without changing its root pathname.
//
// Example: Root uses JSON base64 while descriptive Basis remains ordinary text.
func (p PublicationEvidence) MarshalJSON() ([]byte,error) {
	return json.Marshal(publicationWire{Mode:p.Mode,Root:[]byte(p.Root),IndexDigest:p.IndexDigest,Basis:p.Basis})
}

// UnmarshalJSON reconstructs descriptive publication context, never an active scope.
//
// Example: loading an index fingerprint cannot recreate its caller-owned exclusion boundary.
func (p *PublicationEvidence) UnmarshalJSON(data []byte) error {
	var wire publicationWire
	if err:=decodeWire(data,&wire); err!=nil { return err }
	*p=PublicationEvidence{Mode:wire.Mode,Root:string(wire.Root),IndexDigest:wire.IndexDigest,Basis:wire.Basis}
	return nil
}

// decodeWire rejects unknown fields and extra values in one descriptor object.
//
// Example: nested declaration and journal records share strict structural decoding.
func decodeWire[T any](
	data []byte,
	value *T,
) error {
	decoder:=json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err:=decoder.Decode(value); err!=nil { return err }
	var trailing json.RawMessage
	if err:=decoder.Decode(&trailing); !errors.Is(err,io.EOF) { return errors.New("trailing descriptor data") }
	return nil
}
