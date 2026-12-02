package parcel

import (
	"context"
	"fmt"
	"reflect"
	"sync"
)

// parcelableClassFactory creates an empty value of one registered class.
//
// Example: the factory for "android.content.Intent" returns a new *Intent.
type parcelableClassFactory interface {
	newParcelable() Parcelable
	goType() reflect.Type
}

// parcelableClassOf is the parcelableClassFactory of the Go type T.
//
// Example: parcelableClassOf[content.Intent]{}.
type parcelableClassOf[T any, PT interface {
	*T
	Parcelable
}] struct{}

// newParcelable returns a new zero *T.
//
// Example: decoding a VAL_PARCELABLE of a registered class.
func (parcelableClassOf[T, PT]) newParcelable() Parcelable { return PT(new(T)) }

// goType returns T's reflect type, used to detect conflicting registrations.
//
// Example: two packages registering the same class with different types.
func (parcelableClassOf[T, PT]) goType() reflect.Type { return reflect.TypeFor[T]() }

// parcelableClasses maps a Java Parcelable class name (as Parcel.writeParcelable
// writes it, nested classes joined with '$') to the Go type decoding it.
// Generated packages fill it from init, so only linked types decode.
var parcelableClasses sync.Map

// RegisterParcelableClass makes VAL_PARCELABLE values whose creator class is
// javaClass decode into *T. Registering one class with two different Go
// types is a generator bug and panics.
// Registered decoders read raw FD or PFD fields with the typed read APIs.
// Completed values that own native resources use DecodeFDSemanticOwner instead.
//
// Example: generated code calls RegisterParcelableClass[Intent]("android.content.Intent") from init.
func RegisterParcelableClass[T any, PT interface {
	*T
	Parcelable
}](javaClass string) {
	factory := parcelableClassOf[T, PT]{}
	prev, loaded := parcelableClasses.LoadOrStore(javaClass, parcelableClassFactory(factory))
	if loaded && prev.(parcelableClassFactory).goType() != factory.goType() {
		panic(fmt.Sprintf("parcel: Java class %q registered as both %v and %v", javaClass, prev.(parcelableClassFactory).goType(), factory.goType()))
	}
}

// ParcelableValue is VAL_PARCELABLE of a class registered with
// RegisterParcelableClass, decoded into its generated Go type.
//
// Example: an Intent extra holding a ComponentName.
type ParcelableValue struct {
	Class      string
	Parcelable Parcelable
}

// Tag returns ValParcelable.
//
// Example: ParcelableValue{}.Tag().
func (ParcelableValue) Tag() valueTag { return valueTag(ValParcelable) }

// readParcelable reads a VAL_PARCELABLE body up to end: the creator class
// name, then the class body, decoded when the class is registered and kept
// as RawParcelable bytes otherwise.
//
// Example: an Intent extra of any Parcelable class.
func (p *Parcel) readParcelable(end int) (Value, error) {
	class, err := p.ReadNullableString16()
	if err != nil {
		return nil, fmt.Errorf("parcel: reading parcelable class: %w", err)
	}
	if class == nil {
		return NullValue{}, p.expectEnd(end)
	}
	factory, ok := parcelableClasses.Load(*class)
	if !ok {
		body, err := p.readRawBody(end)
		if err != nil {
			return nil, err
		}
		return RawParcelable{Class: *class, Body: body}, nil
	}
	v := factory.(parcelableClassFactory).newParcelable()
	if err := v.UnmarshalParcel(p); err != nil {
		return nil, fmt.Errorf("parcel: decoding %s: %w", *class, err)
	}
	if err := p.expectEnd(end); err != nil {
		return nil, fmt.Errorf("parcel: decoding %s: %w", *class, err)
	}
	return ParcelableValue{Class: *class, Parcelable: v}, nil
}

// writeParcelable writes a VAL_PARCELABLE body: class name, then the body.
//
// Example: re-emitting a decoded Intent extra.
func (p *Parcel) writeParcelable(
	ctx context.Context,
	v ParcelableValue,
) error {
	p.WriteString16(v.Class)
	return v.Parcelable.MarshalParcel(ctx, p)
}
