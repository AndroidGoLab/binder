package settings

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/android/content"
	"github.com/AndroidGoLab/binder/android/database"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// URI returns the content URI of a setting, e.g.
// content://settings/system/screen_brightness.
func URI(table Table, name string) string {
	return "content://" + authority + "/" + string(table) + "/" + name
}

// Change is one content-change notification.
type Change struct {
	SelfChange bool
	URIs       []string
	Flags      int32
	UserID     int32
}

// Observer is a registered IContentObserver; Close unregisters it.
type Observer struct {
	cs   binder.IBinder
	stub *binder.StubBinder
}

type observerReceiver struct {
	onChange func(Change)
}

func (*observerReceiver) Descriptor() string { return database.DescriptorIContentObserver }

func (r *observerReceiver) OnTransaction(
	_ context.Context,
	code binder.TransactionCode,
	p *parcel.Parcel,
) (*parcel.Parcel, error) {
	if _, err := p.ReadInterfaceToken(); err != nil {
		return nil, err
	}
	var ch Change
	var err error
	if ch.SelfChange, err = p.ReadBool(); err != nil {
		return nil, err
	}
	switch code {
	case database.TransactionIContentObserverOnChange:
		present, err := p.ReadInt32()
		if err != nil {
			return nil, err
		}
		if present != 0 {
			u, err := readURI(p)
			if err != nil {
				return nil, err
			}
			ch.URIs = []string{u}
		}
	case database.TransactionIContentObserverOnChangeEtc:
		n, err := p.ReadInt32()
		if err != nil {
			return nil, err
		}
		for i := int32(0); i < n; i++ {
			present, err := p.ReadInt32()
			if err != nil {
				return nil, err
			}
			if present == 0 {
				continue
			}
			u, err := readURI(p)
			if err != nil {
				return nil, err
			}
			ch.URIs = append(ch.URIs, u)
		}
		if ch.Flags, err = p.ReadInt32(); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("IContentObserver: unknown transaction code %d", code)
	}
	if ch.UserID, err = p.ReadInt32(); err != nil {
		return nil, err
	}
	r.onChange(ch)
	return nil, nil
}

// Observe registers onChange for changes to uri (see URI). onChange runs on a
// binder thread and must not block for long.
//
// ContentService only accepts observers from processes the activity manager
// knows as app processes: for others (adb shell, root daemons)
// ActivityManagerInternal.checkContentProviderAccess fails with
// "Failed to find PID", which Observe returns as a SecurityException error.
func Observe(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
	uri string,
	notifyForDescendants bool,
	onChange func(Change),
) (*Observer, error) {
	cs, err := sm.GetService(ctx, contentServiceName)
	if err != nil {
		return nil, fmt.Errorf("getting content service: %w", err)
	}
	o := &Observer{cs: cs, stub: binder.NewStubBinder(&observerReceiver{onChange: onChange})}
	o.stub.RegisterWithTransport(ctx, cs.Transport())
	reply, err := transact(ctx, cs, content.DescriptorIContentService, content.MethodIContentServiceRegisterContentObserver, func(p *parcel.Parcel) error {
		writeURI(p, uri)
		p.WriteBool(notifyForDescendants)
		if err := binder.WriteBinderToParcel(ctx, p, o.stub, cs.Transport()); err != nil {
			return err
		}
		p.WriteInt32(cs.Identity().UserID)
		p.WriteInt32(observerTargetSDK)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("registerContentObserver(%q): %w", uri, err)
	}
	recycle(reply)
	return o, nil
}

// Close unregisters the observer.
func (o *Observer) Close(ctx context.Context) error {
	reply, err := transact(ctx, o.cs, content.DescriptorIContentService, content.MethodIContentServiceUnregisterContentObserver, func(p *parcel.Parcel) error {
		return binder.WriteBinderToParcel(ctx, p, o.stub, o.cs.Transport())
	})
	if err != nil {
		return fmt.Errorf("unregisterContentObserver: %w", err)
	}
	recycle(reply)
	return nil
}
