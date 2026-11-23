package parcelspec

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestNestedJavaLayoutPreservesOuterFrame verifies independent class layouts.
//
// Example: Session.Info writes three strings and Session still writes its id.
func TestNestedJavaLayoutPreservesOuterFrame(t *testing.T) {
	t.Parallel()
	layouts := NewJavaExtractor().ExtractSpecsWithNotes(`package android.telecom.Logging;
 class Session {
 int mOuterId;
 static class Info {
 String sessionId, methodPath, ownerInfo;
 void writeToParcel(Parcel p, int flags) {
 p.writeString(sessionId); p.writeString(methodPath); p.writeString(ownerInfo);
 }
 }
 void writeToParcel(Parcel p, int flags) { p.writeInt(mOuterId); }
 }`)
	require.Len(t, layouts, 2)
	require.Equal(t, "Session.Info", layouts[0].Type)
	require.Empty(t, layouts[0].Notes)
	require.Len(t, layouts[0].Fields, 3)
	for i, name := range []string{"SessionId", "MethodPath", "OwnerInfo"} {
		require.Equal(t, name, layouts[0].Fields[i].Name)
		require.Equal(t, "string16", layouts[0].Fields[i].Type)
	}
	require.Equal(t, "Session", layouts[1].Type)
	require.Len(t, layouts[1].Fields, 1)
	require.Equal(t, "OuterId", layouts[1].Fields[0].Name)
}
