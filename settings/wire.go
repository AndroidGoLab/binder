package settings

import (
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"
)

const (
	bundleMagic       = 0x4C444E42 // 'BNDL'
	bundleMagicNative = 0x4C444E44 // 'BNDN'

	valNull    = -1
	valString  = 0
	valInteger = 1
	valLong    = 6
	valBoolean = 9
)

// ReadBundle decodes a nullable android.os.Bundle holding primitive values
// (String, Integer, Long, Boolean, null). Decoding stops at the first entry
// of another type; the parcel is always left after the bundle.
func ReadBundle(p *parcel.Parcel) (map[string]any, error) {
	length, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	if length < 0 {
		return nil, nil
	}
	magic, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	if magic != bundleMagic && magic != bundleMagicNative {
		return nil, fmt.Errorf("bad bundle magic %#x", uint32(magic))
	}
	end := p.Position() + int(length)
	defer p.SetPosition(end)
	out := map[string]any{}
	if length == 0 {
		return out, nil
	}
	n, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	for i := int32(0); i < n; i++ {
		key, err := p.ReadString16()
		if err != nil {
			return nil, err
		}
		typ, err := p.ReadInt32()
		if err != nil {
			return nil, err
		}
		switch typ {
		case valNull:
			out[key] = nil
		case valString:
			s, err := p.ReadNullableString16()
			if err != nil {
				return nil, err
			}
			if s == nil {
				out[key] = nil
			} else {
				out[key] = *s
			}
		case valInteger:
			if out[key], err = p.ReadInt32(); err != nil {
				return nil, err
			}
		case valLong:
			if out[key], err = p.ReadInt64(); err != nil {
				return nil, err
			}
		case valBoolean:
			v, err := p.ReadInt32()
			if err != nil {
				return nil, err
			}
			out[key] = v != 0
		default:
			return out, nil
		}
	}
	return out, nil
}

const (
	uriNull         = 0
	uriString       = 1
	uriOpaque       = 2
	uriHierarchical = 3

	partBoth    = 0
	partEncoded = 1
	partDecoded = 2
)

// writeURI writes a non-null android.net.Uri as a StringUri (typed object).
func writeURI(p *parcel.Parcel, uri string) {
	p.WriteInt32(1)
	p.WriteInt32(uriString)
	p.WriteString(uri)
}

// readURI reads an android.net.Uri body (after any nullability marker).
func readURI(p *parcel.Parcel) (string, error) {
	typ, err := p.ReadInt32()
	if err != nil {
		return "", err
	}
	switch typ {
	case uriNull:
		return "", nil
	case uriString:
		return p.ReadString()
	case uriOpaque:
		scheme, err := p.ReadString()
		if err != nil {
			return "", err
		}
		ssp, err := readURIPart(p)
		if err != nil {
			return "", err
		}
		frag, err := readURIPart(p)
		if err != nil {
			return "", err
		}
		s := scheme + ":" + ssp
		if frag != "" {
			s += "#" + frag
		}
		return s, nil
	case uriHierarchical:
		scheme, err := p.ReadString()
		if err != nil {
			return "", err
		}
		var parts [4]string // authority, path, query, fragment
		for i := range parts {
			if parts[i], err = readURIPart(p); err != nil {
				return "", err
			}
		}
		s := ""
		if scheme != "" {
			s = scheme + ":"
		}
		if parts[0] != "" {
			s += "//" + parts[0]
		}
		s += parts[1]
		if parts[2] != "" {
			s += "?" + parts[2]
		}
		if parts[3] != "" {
			s += "#" + parts[3]
		}
		return s, nil
	default:
		return "", fmt.Errorf("unknown Uri type %d", typ)
	}
}

// readURIPart reads a Uri.Part / Uri.PathPart, preferring the encoded form.
func readURIPart(p *parcel.Parcel) (string, error) {
	rep, err := p.ReadInt32()
	if err != nil {
		return "", err
	}
	switch rep {
	case partBoth:
		enc, err := p.ReadString()
		if err != nil {
			return "", err
		}
		if _, err := p.ReadString(); err != nil {
			return "", err
		}
		return enc, nil
	case partEncoded, partDecoded:
		return p.ReadString()
	default:
		return "", fmt.Errorf("unknown Uri.Part representation %d", rep)
	}
}
