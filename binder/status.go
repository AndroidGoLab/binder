package binder

import (
	"errors"
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"

	aidlerrors "github.com/AndroidGoLab/binder/errors"
)

// statusExtentWidth is the byte width of an inclusive int32 extent.
//
// Example: a size of four represents an empty payload.
const statusExtentWidth = 4

// skipFatReplyHeader reads the header size from the current position
// and advances past the header data. The headerSize field is measured
// from its own start, so we record the position before reading headerSize,
// then seek to startPos + headerSize.
func skipFatReplyHeader(p *parcel.Parcel) error {
	startPos := p.Position()
	headerSize, err := p.ReadInt32()
	if err != nil {
		return fmt.Errorf("binder: reading fat reply header size: %w", err)
	}
	if headerSize < 4 {
		return fmt.Errorf("binder: invalid fat reply header size: %d", headerSize)
	}
	if startPos+int(headerSize) > p.Len() {
		return fmt.Errorf("binder: fat reply header size %d exceeds data length %d", headerSize, p.Len()-startPos)
	}
	p.SetPosition(startPos + int(headerSize))
	return nil
}

// skipStatusExtent consumes a size-inclusive exception field without clamping.
//
// Example: reject a truncated stack before reporting a service refusal.
func skipStatusExtent(
	p *parcel.Parcel,
	field string,
) error {
	size, err := p.ReadInt32()
	if err != nil {
		return fmt.Errorf("binder: reading %s size: %w", field, err)
	}
	if size == 0 {
		return nil
	}
	pos := p.Position()
	if size < statusExtentWidth || int(size)-statusExtentWidth > p.Len()-pos || size%statusExtentWidth != 0 {
		return fmt.Errorf("binder: invalid %s size %d with %d payload bytes remaining", field, size, p.Len()-pos)
	}
	p.SetPosition(pos + (int(size) - statusExtentWidth))
	return nil
}

// ReadStatus reads an AIDL Status from a reply parcel.
// Returns nil if the status indicates success (ExceptionNone).
// Returns a *aidlerrors.StatusError if an exception is present.
//
// Android Java services may prepend reply parcels with "fat reply headers":
//   - EX_HAS_NOTED_APPOPS_REPLY_HEADER (-127): AppOps header, skip then read
//     the real exception code.
//   - EX_HAS_REPLY_HEADER (-128): skip the StrictMode header, then decode the
//     following word as an exception code. Java success replies can start the
//     payload there instead, so this does not preserve that payload position.
//
// Example: decode the status before consuming a generated call's return values.
func ReadStatus(p *parcel.Parcel) error {
	code, err := p.ReadInt32()
	if err != nil {
		return fmt.Errorf("binder: reading status exception code: %w", err)
	}

	exception := aidlerrors.ExceptionCode(code)

	// Handle fat reply headers using sequential if statements (matching AOSP).
	// After an AppOps header, the next exception code may itself be a
	// StrictMode reply header, so both must be checked in sequence.
	if exception == aidlerrors.ExHasNotedAppOpsHeader { // -127
		if err := skipFatReplyHeader(p); err != nil {
			return err
		}
		// Read the real exception code after the header.
		code, err = p.ReadInt32()
		if err != nil {
			return fmt.Errorf("binder: reading status exception code after AppOps header: %w", err)
		}
		exception = aidlerrors.ExceptionCode(code)
	}

	if exception == aidlerrors.ExHasReplyHeader { // -128
		if err := skipFatReplyHeader(p); err != nil {
			return err
		}
		// TODO: Preserve the payload position of Java StrictMode success replies.
		// Interpret the following word as the exception code.
		code, err = p.ReadInt32()
		if err != nil {
			return fmt.Errorf("binder: reading status exception code after reply header: %w", err)
		}
		exception = aidlerrors.ExceptionCode(code)
	}

	if exception == aidlerrors.ExceptionNone {
		return nil
	}

	// Read the exception message (String16).
	msg, err := p.ReadString16()
	if err != nil {
		return fmt.Errorf("binder: reading status message: %w", err)
	}

	if err := skipStatusExtent(p, "status trace"); err != nil {
		return err
	}

	statusErr := &aidlerrors.StatusError{
		Exception: exception,
		Message:   msg,
	}

	// For service-specific exceptions, read the error code.
	if exception == aidlerrors.ExceptionServiceSpecific {
		errCode, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("binder: reading service-specific error code: %w", err)
		}

		statusErr.ServiceSpecificCode = errCode
	}

	if exception == aidlerrors.ExceptionParcelable {
		if err := skipStatusExtent(p, "parcelable exception"); err != nil {
			return err
		}
	}

	return enrichWithSELinuxContext(statusErr)
}

// WriteStatus writes an AIDL Status to a parcel.
// If err is nil, writes ExceptionNone (success).
// If err is a *aidlerrors.StatusError, writes its contents.
// Otherwise, wraps the error as ExceptionIllegalState.
//
// Example: write a typed service exception into an AIDL reply.
func WriteStatus(
	p *parcel.Parcel,
	err error,
) {
	if err == nil {
		p.WriteInt32(int32(aidlerrors.ExceptionNone))
		return
	}

	var statusErr *aidlerrors.StatusError
	if errors.As(err, &statusErr) {
		p.WriteInt32(int32(statusErr.Exception))
		p.WriteString16(statusErr.Message)
		p.WriteInt32(0) // no remote stack trace

		if statusErr.Exception == aidlerrors.ExceptionServiceSpecific {
			p.WriteInt32(statusErr.ServiceSpecificCode)
		}

		if statusErr.Exception == aidlerrors.ExceptionParcelable {
			p.WriteInt32(0) // Native representation: no parcelable blob is sent.
		}

		return
	}

	// For non-StatusError errors, wrap as IllegalState. This is more
	// appropriate than TransactionFailed (-129) for application errors
	// because TransactionFailed indicates a transport-level failure,
	// while IllegalState (-5) signals an application-level error condition.
	p.WriteInt32(int32(aidlerrors.ExceptionIllegalState))
	p.WriteString16(err.Error())
	p.WriteInt32(0) // no remote stack trace
}
