package binder

import "testing"

// capabilityTestEndpoint supplies an endpoint-specific snapshot.
//
// Example: an adapter can expose remote facts without a transport.
type capabilityTestEndpoint struct {
	profileTestBinder
	capabilities ProtocolCapabilities
}

// ProtocolCapabilities returns the endpoint's snapshot by value.
//
// Example: an unknown endpoint remains authoritative over its transport.
func (b *capabilityTestEndpoint) ProtocolCapabilities() ProtocolCapabilities { return b.capabilities }

// TestProtocolCapabilitiesPrecedence checks endpoint authority and value copies.
//
// Example: independent peers retain different target APIs regardless of query order.
func TestProtocolCapabilitiesPrecedence(t *testing.T) {
	t.Parallel()
	a := &capabilityTestEndpoint{capabilities: ProtocolCapabilities{APILevel: 34}}
	b := &capabilityTestEndpoint{capabilities: ProtocolCapabilities{APILevel: 36}}
	first := ProtocolCapabilitiesFromBinder(a)
	second := ProtocolCapabilitiesFromBinder(b)
	if first.APILevel != 34 || second.APILevel != 36 { t.Fatalf("snapshots %+v %+v", first, second) }
	first.APILevel = 1
	if ProtocolCapabilitiesFromBinder(a).APILevel != 34 { t.Fatal("returned value changed endpoint") }
	transport := &profileProviderTransport{profile: 1}
	unknown := &capabilityTestEndpoint{profileTestBinder: profileTestBinder{transport: transport}}
	if got := ProtocolCapabilitiesFromBinder(unknown); got != (ProtocolCapabilities{}) { t.Fatalf("endpoint unknown was overridden: %+v", got) }
	if got := ProtocolCapabilitiesFromBinder(nil); got != (ProtocolCapabilities{}) { t.Fatalf("nil endpoint: %+v", got) }
}
