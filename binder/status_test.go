package binder

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aidlerrors "github.com/AndroidGoLab/binder/errors"
	"github.com/AndroidGoLab/binder/parcel"
)

func TestReadStatus_ExceptionNone(t *testing.T) {
	p := parcel.New()
	p.WriteInt32(int32(aidlerrors.ExceptionNone))
	p.SetPosition(0)

	err := ReadStatus(p)
	assert.NoError(t, err)
}

func TestWriteStatusNil_ReadStatus(t *testing.T) {
	p := parcel.New()
	WriteStatus(p, nil)
	p.SetPosition(0)

	err := ReadStatus(p)
	assert.NoError(t, err)
}

func TestWriteStatusError_ReadStatus(t *testing.T) {
	original := &aidlerrors.StatusError{
		Exception: aidlerrors.ExceptionIllegalArgument,
		Message:   "bad argument",
	}

	p := parcel.New()
	WriteStatus(p, original)
	p.SetPosition(0)

	err := ReadStatus(p)
	require.Error(t, err)

	var statusErr *aidlerrors.StatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, aidlerrors.ExceptionIllegalArgument, statusErr.Exception)
	assert.Equal(t, "bad argument", statusErr.Message)
}

func TestWriteStatusServiceSpecific_ReadStatus(t *testing.T) {
	original := &aidlerrors.StatusError{
		Exception:           aidlerrors.ExceptionServiceSpecific,
		Message:             "service error",
		ServiceSpecificCode: 42,
	}

	p := parcel.New()
	WriteStatus(p, original)
	p.SetPosition(0)

	err := ReadStatus(p)
	require.Error(t, err)

	var statusErr *aidlerrors.StatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, aidlerrors.ExceptionServiceSpecific, statusErr.Exception)
	assert.Equal(t, "service error", statusErr.Message)
	assert.Equal(t, int32(42), statusErr.ServiceSpecificCode)
}

func TestWriteStatusGenericError_ReadStatus(t *testing.T) {
	original := fmt.Errorf("something went wrong")

	p := parcel.New()
	WriteStatus(p, original)
	p.SetPosition(0)

	err := ReadStatus(p)
	require.Error(t, err)

	var statusErr *aidlerrors.StatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, aidlerrors.ExceptionIllegalState, statusErr.Exception)
	assert.Equal(t, "something went wrong", statusErr.Message)
}

func TestReadStatus_TruncatedTraceString(t *testing.T) {
	// The inclusive trace extent describes bytes that are absent.
	p := parcel.New()
	p.WriteInt32(int32(aidlerrors.ExceptionServiceSpecific)) // exception code
	p.WriteString16("service error")                         // message
	p.WriteInt32(100)                                        // traceSize: self-describing header claiming 100 bytes
	// Deliberately omit the trace data — parcel is truncated here.

	p.SetPosition(0)

	err := ReadStatus(p)
	require.ErrorContains(t, err, "invalid status trace size")

	// Must NOT be a StatusError with garbage ServiceSpecificCode.
	var statusErr *aidlerrors.StatusError
	assert.False(t, errors.As(err, &statusErr),
		"truncated parcel must not produce a StatusError with garbage fields")
}

func TestWriteStatusParcelableWithoutBlobUsesNativeZero(t *testing.T) {
	t.Parallel()
	p := parcel.New()
	t.Cleanup(func() { require.NoError(t, p.Recycle()) })
	WriteStatus(p, &aidlerrors.StatusError{Exception: aidlerrors.ExceptionParcelable, Message: "refused"})
	p.SetPosition(0)
	exception, err := p.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, aidlerrors.ExceptionParcelable, exception)
	message, err := p.ReadString16()
	require.NoError(t, err)
	require.Equal(t, "refused", message)
	trace, err := p.ReadInt32()
	require.NoError(t, err)
	require.Zero(t, trace)
	blob, err := p.ReadInt32()
	require.NoError(t, err)
	require.Zero(t, blob)
}
