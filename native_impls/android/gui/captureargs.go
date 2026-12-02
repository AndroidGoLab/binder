package gui

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

// CaptureArgs contains common arguments for screen capture operations.
//
// The original Android 14 contract uses a flat cpp_header parcelable. Verified
// newer builds use AIDL-sized CaptureArgs and a sized, non-null ARect.
//
// Example: set PixelFormat and frame scale for a by-ID display capture.
type CaptureArgs struct {
	PixelFormat               int32
	SourceCrop                ARect
	FrameScaleX               float32
	FrameScaleY               float32
	CaptureSecureLayers       bool
	Uid                       int32
	Dataspace                 int32
	AllowProtected            bool
	Grayscale                 bool
	ExcludeHandles            []binder.IBinder
	HintForSeamlessTransition bool
}

// Require CaptureArgs to implement request parcel serialization.
//
// Example: use the compiled binding for flat Android 14 capture arguments.
var _ parcel.Parcelable = (*CaptureArgs)(nil)

// structuredCaptureArgs identifies capture profiles using sized AIDL arguments.
//
// Example: encode the nested ARect as a structured object, not four raw words.
func structuredCaptureArgs(profile binder.SurfaceComposerCapture) bool {
	switch profile {
	case binder.SurfaceComposerCaptureStructured, binder.SurfaceComposerCaptureStructuredWithBlur:
		return true
	default:
		return false
	}
}

// MarshalParcel writes the flat native parcelable used by the compiled bindings.
//
// Example: encode CaptureArgs for a legacy layer-capture request.
func (s *CaptureArgs) MarshalParcel(
	ctx context.Context,
	p *parcel.Parcel,
) error {
	return s.marshalCaptureByID(ctx, p, binder.SurfaceComposerCaptureAndroid14R35)
}

// marshalCaptureByID writes the arguments for one verified by-ID contract.
//
// Example: write a sized crop on a verified newer build.
func (s *CaptureArgs) marshalCaptureByID(
	ctx context.Context,
	p *parcel.Parcel,
	profile binder.SurfaceComposerCapture,
) error {
	structured := structuredCaptureArgs(profile)
	var header int
	if structured {
		header = parcel.WriteParcelableHeader(p)
	}
	p.WriteInt32(s.PixelFormat)

	if structured {
		p.WriteInt32(1)
		if err := s.SourceCrop.MarshalParcel(ctx, p); err != nil {
			return err
		}
	} else {
		p.WriteInt32(s.SourceCrop.Left)
		p.WriteInt32(s.SourceCrop.Top)
		p.WriteInt32(s.SourceCrop.Right)
		p.WriteInt32(s.SourceCrop.Bottom)
	}

	p.WriteFloat32(s.FrameScaleX)
	p.WriteFloat32(s.FrameScaleY)
	p.WriteBool(s.CaptureSecureLayers)
	p.WriteInt32(s.Uid)
	p.WriteInt32(s.Dataspace)
	p.WriteBool(s.AllowProtected)
	p.WriteBool(s.Grayscale)

	// excludeHandles: C++ writes size (int32) then N strong binders.
	// An empty set writes 0, not -1.
	p.WriteInt32(int32(len(s.ExcludeHandles)))
	for _, h := range s.ExcludeHandles {
		if err := binder.WriteBinderToParcel(ctx, p, h, nil); err != nil {
			return err
		}
	}

	p.WriteBool(s.HintForSeamlessTransition)
	if structured {
		parcel.WriteParcelableFooter(p, header)
	}
	return nil
}

// UnmarshalParcel reads the flat native parcelable used by the compiled bindings.
//
// Example: decode CaptureArgs in a legacy interface stub.
func (s *CaptureArgs) UnmarshalParcel(
	p *parcel.Parcel,
) error {
	var err error

	s.PixelFormat, err = p.ReadInt32()
	if err != nil {
		return err
	}

	s.SourceCrop.Left, err = p.ReadInt32()
	if err != nil {
		return err
	}
	s.SourceCrop.Top, err = p.ReadInt32()
	if err != nil {
		return err
	}
	s.SourceCrop.Right, err = p.ReadInt32()
	if err != nil {
		return err
	}
	s.SourceCrop.Bottom, err = p.ReadInt32()
	if err != nil {
		return err
	}

	s.FrameScaleX, err = p.ReadFloat32()
	if err != nil {
		return err
	}
	s.FrameScaleY, err = p.ReadFloat32()
	if err != nil {
		return err
	}
	s.CaptureSecureLayers, err = p.ReadBool()
	if err != nil {
		return err
	}
	s.Uid, err = p.ReadInt32()
	if err != nil {
		return err
	}
	s.Dataspace, err = p.ReadInt32()
	if err != nil {
		return err
	}
	s.AllowProtected, err = p.ReadBool()
	if err != nil {
		return err
	}
	s.Grayscale, err = p.ReadBool()
	if err != nil {
		return err
	}

	n, err := p.ReadInt32()
	if err != nil {
		return err
	}
	if n < 0 || int(n) > (p.Len()-p.Position())/4 {
		return fmt.Errorf("invalid CaptureArgs excluded handle count %d", n)
	}
	s.ExcludeHandles = nil
	if n != 0 {
		s.ExcludeHandles = make([]binder.IBinder, n)
		for i := range s.ExcludeHandles {
			handle, err := binder.ReadBinderFromParcel(p, nil, binder.CallerIdentity{})
			if err != nil {
				return err
			}
			s.ExcludeHandles[i] = handle
		}
	}

	s.HintForSeamlessTransition, err = p.ReadBool()
	if err != nil {
		return err
	}

	return nil
}
