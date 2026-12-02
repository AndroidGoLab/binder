package parcel

import (
	"errors"
	"fmt"
	"slices"
)

// FDDecodeRelease releases a completed self-owning value on decode failure.
//
// Example: roll back a decoded graphic buffer and fence as one owner.
type FDDecodeRelease interface {
	// ReleaseFDDecode closes the resource without publishing it.
	//
	// Example: release a capture result rejected by a later outer field.
	ReleaseFDDecode() error
}

// fdDecodeJournal holds one root and its active nested savepoints.
//
// Example: a standalone composite commits only after its complete frame parses.
type fdDecodeJournal struct {
	epoch   uint64
	depth   int
	strict  int
	actions []fdDecodeAction
}

// fdDecodeAction keeps one flat receipt, semantic owner, or retained child.
//
// Example: close the receipt only if no published owner receives it.
type fdDecodeAction struct {
	offset  int
	release FDDecodeRelease
	group   *FDDecodeGroup
}

// FDDecodeScope is a stack-ordered transaction on a Parcel's received custody.
//
// Example: defer Finish on a typed request and Commit just before invoking its implementation.
type FDDecodeScope struct {
	parcel *Parcel
	mark   FDDecodeMark
	depth  int
	strict bool
}

// BeginFDDecode joins the active typed scope or starts a standalone scope.
// Standalone borrowed parcels retain their ordinary borrowed read contract.
//
// Example: protect a nested structured Parcelable without publishing at its inner end.
func (p *Parcel) BeginFDDecode() FDDecodeScope { return p.beginFDDecode(false) }

// BeginTypedFDDecode requires exact live received provenance for non-null descriptors.
//
// Example: use a strict root for generated RPC request and reply parsing.
func (p *Parcel) BeginTypedFDDecode() FDDecodeScope { return p.beginFDDecode(true) }

// beginFDDecode records a savepoint without allocating until a real owner appears.
//
// Example: null and primitive-only child reads have no journal entries.
func (p *Parcel) beginFDDecode(strict bool) FDDecodeScope {
	d := &p.fdDecode
	if d.depth == 0 {
		d.epoch++
	}
	d.depth++
	if strict {
		d.strict++
	}
	return FDDecodeScope{parcel: p, mark: p.MarkFDDecode(), depth: d.depth, strict: strict}
}

// Finish rolls back a failed scope, joining close errors, or commits on success.
// A successful child retains its claims in the root without publishing them.
//
// Example: defer scope.Finish(&err) with a named return error.
func (s *FDDecodeScope) Finish(err *error) {
	if s.parcel == nil {
		return
	}
	if *err == nil {
		s.Commit()
		return
	}
	p := s.leave()
	if p == nil {
		return
	}
	if rollbackErr := p.rollbackFDActionsSince(s.mark.index); rollbackErr != nil {
		*err = errors.Join(*err, rollbackErr)
	}
}

// Commit finishes this savepoint without I/O, publishing only at the root.
//
// Example: detach request ownership before user code is called.
func (s *FDDecodeScope) Commit() {
	if p := s.leave(); p != nil && p.fdDecode.depth == 0 {
		p.publishFDActionList(p.fdDecode.actions)
		p.fdDecode.actions = nil
	}
}

// leave validates and pops one savepoint once, without disposing resources.
//
// Example: a deferred Finish after explicit Commit is harmless.
func (s *FDDecodeScope) leave() *Parcel {
	p := s.parcel
	s.parcel = nil
	if p == nil || p.fdDecode.epoch != s.mark.epoch {
		return nil
	}
	if p.fdDecode.depth != s.depth {
		panic("parcel: FD scopes must finish in stack order")
	}
	p.fdDecode.depth--
	if s.strict {
		p.fdDecode.strict--
	}
	return p
}

// FDDecodeMark records the start of a candidate value in the active journal.
//
// Example: mark a candidate decoded under an existing map key.
type FDDecodeMark struct {
	parcel *Parcel
	epoch  uint64
	index  int
}

// MarkFDDecode returns a mark to be grouped after a successful child decode.
//
// Example: call before decoding a replaceable value.
func (p *Parcel) MarkFDDecode() FDDecodeMark {
	return FDDecodeMark{parcel: p, epoch: p.fdDecode.epoch, index: len(p.fdDecode.actions)}
}

// FDDecodeGroup is one retained holder of a shared, provisionally decoded resource group.
//
// Example: track each supported reference to one squashed owning value.
type FDDecodeGroup struct {
	parcel    *Parcel
	epoch     uint64
	body      *fdDecodeGroupBody
	discarded bool
}

// fdDecodeGroupBody owns child actions while at least one root holder retains it.
//
// Example: discarding one duplicate alias does not free another live alias's FD.
type fdDecodeGroupBody struct {
	refs    int
	actions []fdDecodeAction
}

// GroupFDDecode replaces the journal suffix since mark with one retained holder.
// A descriptor-free suffix returns nil. The mark must belong to this root.
//
// Example: attach a group to a map entry so replacement can discard its ownership.
func (p *Parcel) GroupFDDecode(mark FDDecodeMark) *FDDecodeGroup {
	d := &p.fdDecode
	if d.depth == 0 || mark.parcel != p || mark.epoch != d.epoch || mark.index > len(d.actions) {
		panic("parcel: invalid FD decode mark")
	}
	suffix := d.actions[mark.index:]
	active := suffix[:0]
	for _, action := range suffix {
		if action.group == nil || !action.group.discarded {
			active = append(active, action)
		}
	}
	actions := slices.Clone(active)
	clear(suffix)
	d.actions = d.actions[:mark.index]
	if len(actions) == 0 {
		return nil
	}
	return p.retainFDGroup(&fdDecodeGroupBody{actions: actions})
}

// retainFDGroup appends one holder to the current root's ownership graph.
//
// Example: a squash alias shares a decoded group's live ownership.
func (p *Parcel) retainFDGroup(body *fdDecodeGroupBody) *FDDecodeGroup {
	body.refs++
	group := &FDDecodeGroup{parcel: p, epoch: p.fdDecode.epoch, body: body}
	p.fdDecode.actions = append(p.fdDecode.actions, fdDecodeAction{group: group})
	return group
}

// Share attaches another holder for this group's live underlying value.
// A nil holder represents an FD-free value and is shareable without work.
//
// Example: preserve a squash alias after a map drops its first occurrence.
func (g *FDDecodeGroup) Share(p *Parcel) (*FDDecodeGroup, error) {
	if g == nil {
		return nil, nil
	}
	if g.parcel != p || g.epoch != p.fdDecode.epoch || p.fdDecode.depth == 0 || g.body.refs == 0 {
		return nil, fmt.Errorf("parcel: FD decode group is no longer live")
	}
	return p.retainFDGroup(g.body), nil
}

// Discard releases this holder once, disposing claims only if it was the last.
// A nil or already settled holder needs no cleanup.
//
// Example: discard ownership of the overwritten entry after map replacement.
func (g *FDDecodeGroup) Discard() error {
	if g == nil || g.epoch != g.parcel.fdDecode.epoch || g.parcel.fdDecode.depth == 0 {
		return nil
	}
	return g.release()
}

// release drops one provisional holder and settles the unaliased body.
//
// Example: root abort releases the last retained reference exactly once.
func (g *FDDecodeGroup) release() error {
	if g.discarded || g.body.refs == 0 {
		return nil
	}
	g.discarded = true
	g.body.refs--
	if g.body.refs != 0 {
		return nil
	}
	actions := g.body.actions
	g.body.actions = nil
	return g.parcel.rollbackFDActions(actions)
}

// publishFDActionList publishes each live shared body exactly once.
//
// Example: repeated references do not require multiple FD ownership handoffs.
func (p *Parcel) publishFDActionList(actions []fdDecodeAction) {
	for _, a := range actions {
		switch {
		case a.group != nil:
			p.publishFDGroup(a.group)
		case a.release != nil:
			continue
		default:
			r := p.receivedFDs[a.offset]
			r.state = fdReceiptDelivered
			p.receivedFDs[a.offset] = r
		}
	}
}

// publishFDGroup settles a retained body once without disposing its live values.
//
// Example: multiple retained aliases share one ownership handoff at root commit.
func (p *Parcel) publishFDGroup(group *FDDecodeGroup) {
	if group.discarded || group.body.refs == 0 {
		return
	}
	group.body.refs = 0
	children := group.body.actions
	group.body.actions = nil
	p.publishFDActionList(children)
}

// rollbackFDActionsSince aborts all journal entries added after index.
//
// Example: roll back the current child while retaining its parent's claims.
func (p *Parcel) rollbackFDActionsSince(index int) error {
	a := p.fdDecode.actions[index:]
	err := p.rollbackFDActions(a)
	clear(a)
	p.fdDecode.actions = p.fdDecode.actions[:index]
	if p.fdDecode.depth == 0 {
		p.fdDecode.actions = nil
	}
	return err
}

// rollbackFDActions disposes every acquired receipt or remaining owner once.
//
// Example: a private request parse fails after the first two descriptors.
func (p *Parcel) rollbackFDActions(actions []fdDecodeAction) error {
	var errs []error
	for i := len(actions) - 1; i >= 0; i-- {
		a := actions[i]
		var err error
		switch {
		case a.group != nil:
			err = a.group.release()
		case a.release != nil:
			err = a.release.ReleaseFDDecode()
		default:
			err = p.disposeFDReceipt(a.offset)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// EnrollFDDecodeRelease registers a completed semantic owner under the active root.
// It returns false for a standalone owner with no enclosing decode scope.
//
// Example: register a native capture result as a single acquisition, not its child FDs.
func (p *Parcel) EnrollFDDecodeRelease(owner FDDecodeRelease) bool {
	if p.fdDecode.depth == 0 {
		return false
	}
	p.fdDecode.actions = append(p.fdDecode.actions, fdDecodeAction{release: owner})
	return true
}
