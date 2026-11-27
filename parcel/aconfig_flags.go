package parcel

// AconfigFlags reports the remote image's build-time aconfig flag values.
//
// Example: the aconfig package's snapshot of /system/etc/aconfig_flags.pb.
type AconfigFlags interface {
	// AconfigFlag reports a fully qualified flag's value and whether it is known.
	AconfigFlag(name string) (enabled, known bool)
}

// SetAconfigFlags sets the remote flag snapshot; nil means unknown.
func (p *Parcel) SetAconfigFlags(flags AconfigFlags) { p.aconfigFlags = flags }

// AconfigFlags returns the remote flag snapshot, or nil when unknown.
func (p *Parcel) AconfigFlags() AconfigFlags { return p.aconfigFlags }

// AconfigFlag reports a remote flag; without a snapshot every flag is unknown.
//
// Example: enabled, known := p.AconfigFlag("android.security.prevent_intent_redirect").
func (p *Parcel) AconfigFlag(name string) (enabled, known bool) {
	if p.aconfigFlags == nil {
		return false, false
	}
	return p.aconfigFlags.AconfigFlag(name)
}
