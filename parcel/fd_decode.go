package parcel

import (
	"errors"
	"fmt"
	"slices"
)

// fdDecodeJournal holds one root and its active nested savepoints.
//
// Example: a standalone composite commits only after its complete frame parses.
type fdDecodeJournal struct {
	epoch            uint64
	nextScope        uint64
	activeScope      uint64
	semanticScope    uint64
	semanticOwner    FDSemanticOwner
	semanticChildren *pendingFDChild
	semanticTaken    uint64
	borrowed         uint64
	depth            int
	strict           int
	actions          []fdDecodeAction
}

// fdDecodeActionKind distinguishes an exact receipt, a retained group or a semantic owner.
//
// Example: a zero action cannot silently settle a receipt at offset zero.
type fdDecodeActionKind uint8

const (
	// fdDecodeReceipt settles the reserved receipt at the recorded offset.
	//
	// Example: publish one exact flat descriptor after commit.
	fdDecodeReceipt fdDecodeActionKind = iota + 1
	// fdDecodeRetainedGroup settles one holder of a shared group.
	//
	// Example: drop one overwritten map value without closing a retained alias.
	fdDecodeRetainedGroup
	// fdDecodeSemanticOwner settles a completed stable owner on rollback.
	//
	// Example: release a rejected capture result and its bound resources.
	fdDecodeSemanticOwner
)

// fdDecodeAction keeps one flat receipt, semantic owner, or retained child.
//
// Example: close the receipt only if no published owner receives it.
type fdDecodeAction struct {
	kind    fdDecodeActionKind
	offset  int
	release FDSemanticOwner
	group   *fdDecodeHold
}

// fdDecodeScope identifies one stack-ordered transaction on received custody.
//
// Example: defer Finish on a typed request and Commit just before invoking its implementation.
type fdDecodeScope struct {
	parcel *Parcel
	mark   fdDecodeMark
	id     uint64
	parent uint64
	strict bool
}

// BeginFDDecode joins the active typed scope or starts a standalone scope.
// Standalone borrowed parcels retain their ordinary borrowed read contract.
//
// Example: protect a nested structured Parcelable without publishing at its inner end.
func (p *Parcel) BeginFDDecode() fdDecodeScope { return p.beginFDDecode(false) }

// BeginTypedFDDecode requires exact live received provenance for non-null descriptors.
//
// Example: use a strict root for generated RPC request and reply parsing.
func (p *Parcel) BeginTypedFDDecode() fdDecodeScope { return p.beginFDDecode(true) }

// beginFDDecode records a savepoint without allocating until a real owner appears.
//
// Example: null and primitive-only child reads have no journal entries.
func (p *Parcel) beginFDDecode(strict bool) fdDecodeScope {
	d := &p.fdDecode
	if d.depth == 0 {
		d.epoch++
		d.borrowed = 0
	}
	d.depth++
	parent := d.activeScope
	d.nextScope++
	d.activeScope = d.nextScope
	if strict {
		d.strict++
	}
	return fdDecodeScope{parcel: p, mark: p.markFDDecode(), id: d.activeScope, parent: parent, strict: strict}
}

// Finish aborts a still-open scope and joins cleanup errors to the supplied error.
// Normal success requires an explicit Commit; Finish never publishes.
//
// Example: defer scope.Finish(&err) with a named return error.
func (s fdDecodeScope) Finish(err *error) {
	if s.parcel == nil {
		return
	}
	p := s.leave()
	if p == nil {
		return
	}
	p.fdDecode.borrowed = s.mark.borrowed
	if rollbackErr := p.rollbackFDActionsSince(s.mark.index); rollbackErr != nil {
		*err = errors.Join(*err, rollbackErr)
	}
}

// Commit finishes this savepoint without I/O, publishing only at the root.
//
// Example: detach request ownership before user code is called.
func (s fdDecodeScope) Commit() {
	p := s.leave()
	if p == nil {
		panic("parcel: FD decode scope is not active")
	}
	if p.fdDecode.depth == 0 {
		p.publishFDActionList(p.fdDecode.actions)
		p.fdDecode.actions = nil
	}
}

// leave validates and pops one savepoint once, without disposing resources.
//
// Example: a deferred Finish after explicit Commit is harmless.
func (s fdDecodeScope) leave() *Parcel {
	p := s.parcel
	if p == nil || p.fdDecode.epoch != s.mark.epoch || p.fdDecode.activeScope != s.id {
		return nil
	}
	p.fdDecode.activeScope = s.parent
	p.fdDecode.depth--
	if s.strict {
		p.fdDecode.strict--
	}
	return p
}

// fdDecodeMark records the start of a candidate value in the active journal.
//
// Example: mark a candidate decoded under an existing map key.
type fdDecodeMark struct {
	parcel   *Parcel
	epoch    uint64
	scope    uint64
	index    int
	borrowed uint64
}

// markFDDecode identifies a suffix of the exact active scope.
//
// Example: call before decoding a replaceable value.
func (p *Parcel) markFDDecode() fdDecodeMark {
	d := &p.fdDecode
	return fdDecodeMark{parcel: p, epoch: d.epoch, scope: d.activeScope, index: len(d.actions), borrowed: d.borrowed}
}

// fdDecodeHold is private shared state for one retained link to a decode group.
//
// Example: track each supported reference to one squashed owning value.
type fdDecodeHold struct {
	parcel    *Parcel
	body      *fdDecodeGroupBody
	discarded bool
}

// fdDecodeGroupState distinguishes provisional holders from published and disposed values.
//
// Example: an already published squash alias creates no second rollback owner.
type fdDecodeGroupState uint8

const (
	// fdGroupProvisional is retained in the active decode graph.
	//
	// Example: share a group while its original root is still assembling a value.
	fdGroupProvisional fdDecodeGroupState = iota
	// fdGroupPublished belongs to the published value rather than the journal.
	//
	// Example: decode a later squash alias without taking another descriptor.
	fdGroupPublished
	// fdGroupDisposed no longer owns a usable value.
	//
	// Example: reject a squash alias to a failed composite.
	fdGroupDisposed
)

// fdDecodeGroupBody owns child actions while at least one root holder retains it.
//
// Example: discarding one duplicate alias does not free another live alias's FD.
type fdDecodeGroupBody struct {
	refs    int
	state   fdDecodeGroupState
	actions []fdDecodeAction
}

// groupFDDecode replaces the journal suffix since mark with one retained link.
// A descriptor-free suffix returns nil. The mark must belong to this exact scope.
//
// Example: attach a group to a map entry so replacement can discard its ownership.
func (p *Parcel) groupFDDecode(mark fdDecodeMark) *fdDecodeHold {
	d := &p.fdDecode
	if d.depth == 0 || mark.parcel != p || mark.epoch != d.epoch || mark.scope != d.activeScope || mark.index > len(d.actions) {
		panic("parcel: invalid FD decode mark")
	}
	suffix := d.actions[mark.index:]
	active := suffix[:0]
	for _, action := range suffix {
		if action.kind != fdDecodeRetainedGroup || !action.group.discarded {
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
func (p *Parcel) retainFDGroup(body *fdDecodeGroupBody) *fdDecodeHold {
	body.refs++
	group := &fdDecodeHold{parcel: p, body: body}
	p.fdDecode.actions = append(p.fdDecode.actions, fdDecodeAction{kind: fdDecodeRetainedGroup, group: group})
	return group
}

// share retains a provisional body; published bodies already have their owner.
// A nil body represents an FD-free value and is shareable without work.
//
// Example: preserve a squash alias after a map drops its first occurrence.
func (b *fdDecodeGroupBody) share(p *Parcel) (*fdDecodeHold, error) {
	if b == nil || b.state == fdGroupPublished {
		return nil, nil
	}
	if b.state != fdGroupProvisional || p.fdDecode.depth == 0 {
		return nil, fmt.Errorf("parcel: FD decode group is no longer live")
	}
	return p.retainFDGroup(b), nil
}

// release drops one provisional holder and settles the unaliased body.
//
// Example: root abort releases the last retained reference exactly once.
func (g *fdDecodeHold) release() error {
	if g == nil || g.discarded || g.body.state != fdGroupProvisional {
		return nil
	}
	g.discarded = true
	g.body.refs--
	if g.body.refs != 0 {
		return nil
	}
	g.body.state = fdGroupDisposed
	actions := g.body.actions
	g.body.actions = nil
	return g.parcel.rollbackFDActions(actions)
}

// publishFDActionList publishes each live shared body exactly once.
//
// Example: repeated references do not require multiple FD ownership handoffs.
func (p *Parcel) publishFDActionList(actions []fdDecodeAction) {
	for _, a := range actions {
		switch a.kind {
		case fdDecodeRetainedGroup:
			p.publishFDGroup(a.group)
		case fdDecodeSemanticOwner:
			continue
		case fdDecodeReceipt:
			p.publishFDReceipt(a.offset)
		default:
			panic("parcel: invalid FD decode action")
		}
	}
}

// publishFDGroup settles a retained body once without disposing its live values.
//
// Example: multiple retained aliases share one ownership handoff at root commit.
func (p *Parcel) publishFDGroup(group *fdDecodeHold) {
	if group.discarded || group.body.state != fdGroupProvisional {
		return
	}
	group.body.state = fdGroupPublished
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
		switch a.kind {
		case fdDecodeRetainedGroup:
			err = a.group.release()
		case fdDecodeSemanticOwner:
			err = a.release.ReleaseFDDecode()
		case fdDecodeReceipt:
			err = p.disposeFDReceipt(a.offset, fdReceiptReserved, fdReceiptFlat)
		default:
			panic("parcel: invalid FD decode action")
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// enrollFDDecodeRelease registers a completed semantic owner under the active root.
//
// Example: register a native capture result as a single acquisition, not its child FDs.
func (p *Parcel) enrollFDDecodeRelease(owner FDSemanticOwner) {
	if p.fdDecode.depth == 0 {
		return
	}
	p.fdDecode.actions = append(p.fdDecode.actions, fdDecodeAction{kind: fdDecodeSemanticOwner, release: owner})
}
