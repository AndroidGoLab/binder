package codegen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aidlparser "github.com/AndroidGoLab/binder/tools/pkg/parser"
)

func TestIdentityFieldForParam(t *testing.T) {
	tests := []struct {
		name     string
		param    *aidlparser.ParamDecl
		expected string
	}{
		{
			name: "callingPackage_string",
			param: &aidlparser.ParamDecl{
				ParamName: "callingPackage",
				Type:      &aidlparser.TypeSpecifier{Name: "String"},
			},
			expected: "PackageName",
		},
		{
			name: "opPackageName_string",
			param: &aidlparser.ParamDecl{
				ParamName: "opPackageName",
				Type:      &aidlparser.TypeSpecifier{Name: "String"},
			},
			expected: "PackageName",
		},
		{
			name: "attributionTag_string",
			param: &aidlparser.ParamDecl{
				ParamName: "attributionTag",
				Type:      &aidlparser.TypeSpecifier{Name: "String"},
			},
			expected: "AttributionTag",
		},
		{
			name: "callingFeatureId_string",
			param: &aidlparser.ParamDecl{
				ParamName: "callingFeatureId",
				Type:      &aidlparser.TypeSpecifier{Name: "String"},
			},
			expected: "AttributionTag",
		},
		{
			name: "userId_int",
			param: &aidlparser.ParamDecl{
				ParamName: "userId",
				Type:      &aidlparser.TypeSpecifier{Name: "int"},
			},
			expected: "UserID",
		},
		{
			name: "callingPid_int",
			param: &aidlparser.ParamDecl{
				ParamName: "callingPid",
				Type:      &aidlparser.TypeSpecifier{Name: "int"},
			},
			expected: "PID",
		},
		{
			name: "callingUid_int",
			param: &aidlparser.ParamDecl{
				ParamName: "callingUid",
				Type:      &aidlparser.TypeSpecifier{Name: "int"},
			},
			expected: "UID",
		},
		{
			name: "appUid_int",
			param: &aidlparser.ParamDecl{
				ParamName: "appUid",
				Type:      &aidlparser.TypeSpecifier{Name: "int"},
			},
			expected: "UID",
		},
		{
			name: "packageName_not_identity",
			param: &aidlparser.ParamDecl{
				ParamName: "packageName",
				Type:      &aidlparser.TypeSpecifier{Name: "String"},
			},
			expected: "",
		},
		{
			name: "callingPackage_wrong_type",
			param: &aidlparser.ParamDecl{
				ParamName: "callingPackage",
				Type:      &aidlparser.TypeSpecifier{Name: "int"},
			},
			expected: "",
		},
		{
			name: "callingUid_wrong_type",
			param: &aidlparser.ParamDecl{
				ParamName: "callingUid",
				Type:      &aidlparser.TypeSpecifier{Name: "String"},
			},
			expected: "",
		},
		{
			name: "callingPackage_array_not_identity",
			param: &aidlparser.ParamDecl{
				ParamName: "callingPackage",
				Type:      &aidlparser.TypeSpecifier{Name: "String", IsArray: true},
			},
			expected: "",
		},
		{
			name: "regular_param",
			param: &aidlparser.ParamDecl{
				ParamName: "provider",
				Type:      &aidlparser.TypeSpecifier{Name: "String"},
			},
			expected: "",
		},
		{
			name: "nil_type",
			param: &aidlparser.ParamDecl{
				ParamName: "callingPackage",
				Type:      nil,
			},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := identityFieldForParam(tt.param)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestClassifyParams(t *testing.T) {
	params := []*aidlparser.ParamDecl{
		{
			ParamName: "provider",
			Type:      &aidlparser.TypeSpecifier{Name: "String"},
		},
		{
			ParamName: "callingPackage",
			Type:      &aidlparser.TypeSpecifier{Name: "String"},
		},
		{
			ParamName: "attributionTag",
			Type:      &aidlparser.TypeSpecifier{Name: "String"},
		},
		{
			ParamName: "listenerId",
			Type:      &aidlparser.TypeSpecifier{Name: "String"},
		},
	}

	regular, identity := classifyParams(params)

	require.Len(t, regular, 2)
	assert.Equal(t, "provider", regular[0].ParamName)
	assert.Equal(t, "listenerId", regular[1].ParamName)

	require.Len(t, identity, 2)
	assert.Equal(t, "PackageName", identity[1])
	assert.Equal(t, "AttributionTag", identity[2])
}

func TestClassifyParams_NoIdentity(t *testing.T) {
	params := []*aidlparser.ParamDecl{
		{
			ParamName: "name",
			Type:      &aidlparser.TypeSpecifier{Name: "String"},
		},
		{
			ParamName: "value",
			Type:      &aidlparser.TypeSpecifier{Name: "int"},
		},
	}

	regular, identity := classifyParams(params)

	require.Len(t, regular, 2)
	assert.Empty(t, identity)
}

// requireProxyMethodSignature checks the callable proxy signature, not local result identifiers.
//
// Example: error-only methods may name their error without exposing auto-filled identity parameters.
func requireProxyMethodSignature(
	t *testing.T,
	src []byte,
	proxy string,
	method string,
	params []string,
	results []string,
) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "generated.go", src, parser.AllErrors|parser.SkipObjectResolution)
	require.NoError(t, err)

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != method || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		if types.ExprString(fn.Recv.List[0].Type) != "*"+proxy {
			continue
		}

		var gotParams []string
		for _, field := range fn.Type.Params.List {
			paramType := types.ExprString(field.Type)
			for _, name := range field.Names {
				gotParams = append(gotParams, name.Name+" "+paramType)
			}
			require.NotEmpty(t, field.Names, "proxy parameter must be named")
		}

		require.NotNil(t, fn.Type.Results)
		var gotResults []string
		for _, field := range fn.Type.Results.List {
			resultType := types.ExprString(field.Type)
			for range max(1, len(field.Names)) {
				gotResults = append(gotResults, resultType)
			}
		}
		require.Equal(t, params, gotParams)
		require.Equal(t, results, gotResults)
		return
	}
	require.FailNowf(t, "generated proxy method not found", "%s.%s", proxy, method)
}

func TestGenerateInterface_IdentityParamAutoFilled(t *testing.T) {
	doc := parseAIDL(t, `
		package test;
		interface ILocationManager {
			void registerListener(
				String provider,
				String callingPackage,
				String attributionTag,
				String listenerId
			);
		}
	`)

	require.Len(t, doc.Definitions, 1)
	decl := doc.Definitions[0].(*aidlparser.InterfaceDecl)

	src, err := GenerateInterface(decl, "test", "test.ILocationManager")
	require.NoError(t, err)

	assertFormattedGo(t, src)

	srcStr := string(src)

	// The interface type should omit identity params, matching the proxy
	// signature so that *Proxy satisfies the interface.
	assert.Contains(t, srcStr, "RegisterListener(ctx context.Context, provider string, listenerId string) error")

	// The proxy method signature should omit identity params but keep
	// regular params. Check the proxy func declaration specifically.
	requireProxyMethodSignature(t, src, "LocationManagerProxy", "RegisterListener",
		[]string{"ctx context.Context", "provider string", "listenerId string"}, []string{"error"})

	// Identity should be fetched from the binder.
	assert.Contains(t, srcStr, "_identity := p.Remote.Identity()")

	// Identity fields should be used in parcel writing.
	assert.Contains(t, srcStr, "_identity.PackageName")
	assert.Contains(t, srcStr, "_identity.AttributionTag")
}

func TestGenerateInterface_IdentityParamIntType(t *testing.T) {
	doc := parseAIDL(t, `
		package test;
		interface IService {
			void doWork(String name, int callingUid, int callingPid);
		}
	`)

	require.Len(t, doc.Definitions, 1)
	decl := doc.Definitions[0].(*aidlparser.InterfaceDecl)

	src, err := GenerateInterface(decl, "test", "test.IService")
	require.NoError(t, err)

	assertFormattedGo(t, src)

	srcStr := string(src)

	// The proxy method signature should only have the regular param.
	requireProxyMethodSignature(t, src, "ServiceProxy", "DoWork",
		[]string{"ctx context.Context", "name string"}, []string{"error"})

	// The interface should omit identity params, matching the proxy.
	assert.Contains(t, srcStr, "DoWork(ctx context.Context, name string) error")

	// Identity fields should be written via _identity.
	assert.Contains(t, srcStr, "_identity.UID")
	assert.Contains(t, srcStr, "_identity.PID")
	assert.Contains(t, srcStr, "_data.WriteInt32(_identity.UID)")
	assert.Contains(t, srcStr, "_data.WriteInt32(_identity.PID)")
}

func TestGenerateInterface_NoIdentityParams(t *testing.T) {
	doc := parseAIDL(t, `
		package test;
		interface ISimple {
			void doWork(String name, int value);
		}
	`)

	require.Len(t, doc.Definitions, 1)
	decl := doc.Definitions[0].(*aidlparser.InterfaceDecl)

	src, err := GenerateInterface(decl, "test", "test.ISimple")
	require.NoError(t, err)

	assertValidGo(t, src)

	srcStr := string(src)

	// No identity usage when there are no identity params.
	assert.NotContains(t, srcStr, "_identity")
	assert.NotContains(t, srcStr, "p.Remote.Identity()")

	// All params should be in the proxy signature.
	assert.Contains(t, srcStr, "name string")
	assert.Contains(t, srcStr, "value int32")
}

func TestGenerateInterface_AmbiguousPackageNameNotAutoFilled(t *testing.T) {
	doc := parseAIDL(t, `
		package test;
		interface IInstaller {
			void install(String packageName, String callingPackage);
		}
	`)

	require.Len(t, doc.Definitions, 1)
	decl := doc.Definitions[0].(*aidlparser.InterfaceDecl)

	src, err := GenerateInterface(decl, "test", "test.IInstaller")
	require.NoError(t, err)

	assertFormattedGo(t, src)

	srcStr := string(src)

	// The proxy signature should keep "packageName" (ambiguous) but
	// omit "callingPackage" (unambiguous identity param).
	requireProxyMethodSignature(t, src, "InstallerProxy", "Install",
		[]string{"ctx context.Context", "packageName string"}, []string{"error"})

	// "callingPackage" should be auto-filled from identity.
	assert.Contains(t, srcStr, "_identity.PackageName")
}

func TestGenerateInterface_IdentityParamWithReturn(t *testing.T) {
	doc := parseAIDL(t, `
		package test;
		interface IService {
			int getCount(String opPackageName, String name);
		}
	`)

	require.Len(t, doc.Definitions, 1)
	decl := doc.Definitions[0].(*aidlparser.InterfaceDecl)

	src, err := GenerateInterface(decl, "test", "test.IService")
	require.NoError(t, err)

	assertFormattedGo(t, src)

	srcStr := string(src)

	// The proxy signature should omit opPackageName and return (int32, error).
	requireProxyMethodSignature(t, src, "ServiceProxy", "GetCount",
		[]string{"ctx context.Context", "name string"}, []string{"int32", "error"})

	// The interface should omit identity params, matching the proxy.
	assert.Contains(t, srcStr, "GetCount(ctx context.Context, name string) (int32, error)")

	// opPackageName should be auto-filled from identity.
	assert.Contains(t, srcStr, "_identity.PackageName")
}
