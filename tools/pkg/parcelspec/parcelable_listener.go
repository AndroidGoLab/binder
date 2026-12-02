package parcelspec

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/AndroidGoLab/binder/tools/pkg/javaparser"
	"github.com/antlr4-go/antlr/v4"
)

// parcelableListener walks a Java AST and extracts ParcelableSpec
// from classes that contain writeToParcel methods.
type parcelableListener struct {
	javaparser.BaseJavaParserListener

	packageName       string
	layouts           []JavaLayout
	parcelDestination string
	writerBindings    map[string]bool
	javaClassFrame
	parents      []javaClassFrame
	declarations *JavaDeclarations
	exactOwners  JavaExactOwners
}

// javaClassFrame holds extraction state for the active lexical class.
//
// Example: Session.Info has independent fields from Session.
type javaClassFrame struct {
	className string
	exactWire bool
	notes     []string

	// constants maps constant names (e.g. "HAS_ALTITUDE_MASK") to their
	// integer values, extracted from static final int fields.
	constants map[string]int64

	// hasMethods maps hasXxx() method names to their mask constant names.
	// For example: "hasAltitude" -> "HAS_ALTITUDE_MASK".
	hasMethods map[string]string

	// fieldTypes maps field names (PascalCase, m-prefix stripped) to their
	// declared Java type names. Used to resolve delegate types when the
	// field name differs from the type name (e.g., mSmallIcon -> Icon).
	fieldTypes          map[string]string
	instanceFields      map[string]bool
	declaredFieldTypes  map[string]string
	stringSetParcellers map[string]bool
}

func newParcelableListener(packageName string) *parcelableListener {
	return &parcelableListener{
		packageName: packageName,
	}
}

// EnterClassDeclaration begins a lexical owner and selects its extraction rules.
//
// Example: a selected nested body does not enable its siblings.
func (l *parcelableListener) EnterClassDeclaration(ctx *javaparser.ClassDeclarationContext) {
	l.parents = append(l.parents, l.javaClassFrame)
	name := ""
	if id := ctx.Identifier(); id != nil {
		name = id.GetText()
		if l.className != "" {
			name = l.className + "." + name
		}
	}
	l.javaClassFrame = javaClassFrame{
		className:          name,
		exactWire:          l.exactOwners != nil && l.exactOwners.IncludesJavaOwner(l.packageName+"."+name),
		constants:          make(map[string]int64),
		hasMethods:         make(map[string]string),
		fieldTypes:         make(map[string]string),
		instanceFields:     make(map[string]bool),
		declaredFieldTypes: make(map[string]string),
	}
	// Attribute direct values against all fields, independent of source order.
	//
	// Example: a field declared below writeToParcel is still an instance field.
	l.collectInstanceFields(ctx.ClassBody())
}

// collectInstanceFields indexes declarations regardless of their source order.
//
// Example: a static constant cannot be mistaken for an instance field.
func (l *parcelableListener) collectInstanceFields(body javaparser.IClassBodyContext) {
	if body == nil {
		return
	}
	for _, child := range body.AllClassBodyDeclaration() {
		member := child.MemberDeclaration()
		if member == nil || isStaticField(child) {
			continue
		}
		field := member.FieldDeclaration()
		if field == nil || field.VariableDeclarators() == nil {
			continue
		}
		for _, decl := range field.VariableDeclarators().AllVariableDeclarator() {
			id := decl.VariableDeclaratorId()
			if id == nil || id.Identifier() == nil {
				continue
			}
			l.instanceFields[id.Identifier().GetText()] = true
			if field.TypeType() != nil && len(id.AllLBRACK()) == 0 {
				l.declaredFieldTypes[id.Identifier().GetText()] = field.TypeType().GetText()
			}
		}
	}
}

func (l *parcelableListener) ExitClassDeclaration(_ *javaparser.ClassDeclarationContext) {
	last := len(l.parents) - 1
	l.javaClassFrame = l.parents[last]
	l.parents = l.parents[:last]
}

// EnterFieldDeclaration collects:
// 1. "private static final int HAS_*_MASK = <value>" constants for mask resolution.
// 2. Field name -> type mappings for delegate type resolution.
func (l *parcelableListener) EnterFieldDeclaration(ctx *javaparser.FieldDeclarationContext) {
	if l.className == "" {
		return
	}

	tt := ctx.TypeType()
	if tt == nil {
		return
	}
	rawTypeName := tt.GetText()
	if l.exactWire && rawTypeName == "Parcelling.BuiltIn.ForStringSet" && isStaticFinal(ctx) &&
		ctx.VariableDeclarators() != nil && l.declarations != nil {
		entry := l.declarations.classes[l.packageName+"."+l.className]
		if entry.unit != nil && entry.unit.imported["Parcelling"] == "com.android.internal.util.Parcelling" {
			if l.stringSetParcellers == nil {
				l.stringSetParcellers = make(map[string]bool)
			}
			for _, v := range ctx.VariableDeclarators().AllVariableDeclarator() {
				if id := v.VariableDeclaratorId(); id != nil && id.Identifier() != nil {
					l.stringSetParcellers[id.Identifier().GetText()] = true
				}
			}
		}
	}

	// Collect field name -> type mappings for all fields.
	simpleType := extractSimpleTypeName(rawTypeName)
	if simpleType != "" {
		declarators := ctx.VariableDeclarators()
		if declarators != nil {
			for _, decl := range declarators.AllVariableDeclarator() {
				declID := decl.VariableDeclaratorId()
				if declID == nil {
					continue
				}
				fieldName := deriveFieldName(declID.Identifier().GetText())
				l.fieldTypes[fieldName] = simpleType
			}
		}
	}

	// Collect static final int constants for mask resolution.
	if rawTypeName != "int" || !isStaticFinal(ctx) {
		return
	}

	declarators := ctx.VariableDeclarators()
	if declarators == nil {
		return
	}

	for _, decl := range declarators.AllVariableDeclarator() {
		declID := decl.VariableDeclaratorId()
		if declID == nil {
			continue
		}

		name := declID.GetText()
		init := decl.VariableInitializer()
		if init == nil {
			continue
		}

		value := parseIntExpression(init.GetText())
		l.constants[name] = value
	}
}

// EnterMethodDeclaration is called for each method. It handles two tasks:
//  1. Collects hasXxx() method patterns to map to mask constants.
//  2. Processes writeToParcel methods to extract field specs.
func (l *parcelableListener) EnterMethodDeclaration(ctx *javaparser.MethodDeclarationContext) {
	if l.className == "" {
		return
	}

	id := ctx.Identifier()
	if id == nil {
		return
	}

	methodName := id.GetText()

	switch {
	case strings.HasPrefix(methodName, "has") && methodName != "hashCode":
		l.collectHasMethod(methodName, ctx)
	case (methodName == "writeToParcel" || methodName == "writeToParcelImpl") && !isStaticMethod(ctx):
		l.processWriteToParcel(ctx)
	}
}

// collectHasMethod extracts the mask constant name from a hasXxx() method body.
// It looks for "(mFieldsMask & HAS_*_MASK) != 0" patterns.
func (l *parcelableListener) collectHasMethod(
	methodName string,
	ctx *javaparser.MethodDeclarationContext,
) {
	body := ctx.MethodBody()
	if body == nil {
		return
	}

	// Get the full text of the method body and look for the mask pattern.
	text := body.GetText()

	// Match pattern: mFieldsMask&CONSTANT_NAME
	maskName := extractMaskConstant(text)
	if maskName == "" {
		return
	}

	l.hasMethods[methodName] = maskName
}

// processWriteToParcel walks the writeToParcel method body and extracts
// FieldSpec entries from parcel.writeXxx() calls.
func (l *parcelableListener) processWriteToParcel(
	ctx *javaparser.MethodDeclarationContext,
) {
	body := ctx.MethodBody()
	if body == nil {
		return
	}

	block := body.Block()
	if block == nil {
		return
	}

	l.notes = nil
	l.parcelDestination = ""
	if params := ctx.FormalParameters(); params != nil {
		if first := params.FormalParameter(); first != nil && first.TypeType() != nil && first.VariableDeclaratorId() != nil {
			switch first.TypeType().GetText() {
			case "Parcel", "android.os.Parcel":
				l.parcelDestination = first.VariableDeclaratorId().GetText()
			}
		}
	}
	l.writerBindings = make(map[string]bool)
	recordJavaWriterBindings(ctx, l.writerBindings)
	if !isJavaParcelableEntrypoint(ctx) {
		l.notes = append(l.notes, "layout does not originate in Parcelable.writeToParcel")
	}
	fields := l.extractFieldsFromBlock(block, "")

	if len(fields) == 0 {
		return
	}
	if l.exactWire && l.parcelDestination != "" && isJavaParcelableEntrypoint(ctx) {
		statements := block.AllBlockStatement()
		if len(statements) > 0 && statements[0].GetText() == "if("+l.parcelDestination+".maybeWriteSquashed(this)){return;}" {
			// This call owns the first word of the body, not an outer typed marker.
			fields = append([]FieldSpec{{Name: "Squash", Type: "squash_marker"}}, fields...)
		}
	}

	l.layouts = append(l.layouts, JavaLayout{
		ParcelableSpec: ParcelableSpec{Package: l.packageName, Type: l.className, Fields: fields},
		Notes:          l.notes,
		Writer:         javaParcelWriterSignature(ctx),
	})
}

// sizeVarInfo records a local variable that holds a collection.size() result.
// For example: final int N = mItems.size() produces varName="N", collectionName="mItems".
type sizeVarInfo struct {
	varName        string
	collectionName string
}

// extractFieldsFromBlock walks block statements and extracts FieldSpec entries.
// The condition parameter is set when we're inside a conditional block.
//
// It also recognizes for-loop patterns where a preceding writeInt wrote the
// count of a collection, and the loop body writes each element's fields:
//
//	final int N = mItems.size();
//	dest.writeInt(N);
//	for (int i=0; i<N; i++) { ... }
//
// These are collapsed into a single "repeated" FieldSpec whose Elements
// contain the loop body fields.
func (l *parcelableListener) extractFieldsFromBlock(
	block javaparser.IBlockContext,
	condition string,
) []FieldSpec {
	var fields []FieldSpec

	// Track local variables assigned from .size() calls so we can
	// correlate a subsequent writeInt + for-loop into a "repeated" field.
	sizeVars := map[string]sizeVarInfo{}

	for _, blockStmt := range block.AllBlockStatement() {
		// Check for local variable declarations like: final int N = mItems.size()
		if lvd := blockStmt.LocalVariableDeclaration(); lvd != nil {
			if info, ok := extractSizeVarDecl(lvd); ok {
				sizeVars[info.varName] = info
			}
			if javaLocalHasInitializer(lvd) {
				l.notes = append(l.notes, "unproved initializer "+lvd.GetText())
			}
			continue
		}

		stmt := blockStmt.Statement()
		if stmt == nil {
			continue
		}

		// Check for for-loop: correlate with preceding count field.
		if stmt.FOR() != nil {
			if repeated := l.extractFieldsFromForLoop(stmt, condition, sizeVars, fields); repeated != nil {
				// Remove the preceding count field that the for-loop subsumes.
				if len(fields) > 0 && fields[len(fields)-1].Type == "int32" {
					countName := fields[len(fields)-1].Name
					forControl := stmt.ForControl()
					if forControl != nil {
						condExpr := forControl.Expression()
						if condExpr != nil && strings.Contains(condExpr.GetText(), countName) {
							fields = fields[:len(fields)-1]
						}
					}
				}
				fields = append(fields, *repeated)
				continue
			}
		}

		projected := l.extractFieldsFromStatement(stmt, condition)
		if len(projected) == 0 {
			l.notes = append(l.notes, "skipped "+stmt.GetText())
		}
		fields = append(fields, projected...)
	}

	return fields
}

// extractSizeVarDecl checks if a local variable declaration is of the form
// "final int N = collection.size()" and returns the variable and collection names.
func extractSizeVarDecl(
	lvd javaparser.ILocalVariableDeclarationContext,
) (sizeVarInfo, bool) {
	decls := lvd.VariableDeclarators()
	if decls == nil {
		return sizeVarInfo{}, false
	}

	allDecls := decls.AllVariableDeclarator()
	if len(allDecls) != 1 {
		return sizeVarInfo{}, false
	}

	decl := allDecls[0]
	declID := decl.VariableDeclaratorId()
	if declID == nil {
		return sizeVarInfo{}, false
	}

	init := decl.VariableInitializer()
	if init == nil {
		return sizeVarInfo{}, false
	}

	initText := init.GetText()
	if !strings.HasSuffix(initText, ".size()") {
		return sizeVarInfo{}, false
	}

	collectionName := strings.TrimSuffix(initText, ".size()")

	return sizeVarInfo{
		varName:        declID.Identifier().GetText(),
		collectionName: collectionName,
	}, true
}

// extractFieldsFromForLoop handles a for-loop statement by extracting its
// body fields as elements of a "repeated" FieldSpec. It correlates the loop
// with sizeVars to determine the collection name for the field.
//
// Returns nil if the loop doesn't match the expected pattern or if element
// names contain method calls that the code generator cannot handle.
func (l *parcelableListener) extractFieldsFromForLoop(
	stmt javaparser.IStatementContext,
	condition string,
	sizeVars map[string]sizeVarInfo,
	precedingFields []FieldSpec,
) *FieldSpec {
	forControl := stmt.ForControl()
	if forControl == nil {
		return nil
	}

	// Only handle C-style for loops (not enhanced for).
	if forControl.EnhancedForControl() != nil {
		return nil
	}

	// Extract the loop body.
	bodyStmts := stmt.AllStatement()
	if len(bodyStmts) == 0 {
		return nil
	}

	bodyStmt := bodyStmts[0]
	var bodyFields []FieldSpec
	if blk := bodyStmt.Block(); blk != nil {
		bodyFields = l.extractFieldsFromBlock(blk, condition)
	} else {
		bodyFields = l.extractFieldsFromStatement(bodyStmt, condition)
	}

	if len(bodyFields) == 0 {
		return nil
	}

	// Only produce a repeated field if all element names are clean
	// field references (no method calls like "Get(i)" or "ValueAt(i)")
	// that the code generator cannot map to struct fields.
	if !allCleanFieldNames(bodyFields) {
		return nil
	}

	// Determine the collection name from the loop condition.
	// The condition is typically "i < N" where N is a sizeVar.
	fieldName := "Items" // default fallback
	condExpr := forControl.Expression()
	if condExpr != nil {
		condText := condExpr.GetText()
		for _, info := range sizeVars {
			if strings.Contains(condText, info.varName) {
				fieldName = deriveFieldName(info.collectionName)
				break
			}
		}
	}

	return &FieldSpec{
		Name:      fieldName,
		Type:      "repeated",
		Condition: condition,
		Elements:  bodyFields,
	}
}

// allCleanFieldNames returns true if the loop body fields form a
// well-structured repeated element that the code generator can handle:
//   - At least 2 element fields (single-element loops produce simpler types)
//   - No method calls or array indexing in field names (parentheses/brackets)
//   - Not all delegates (produces empty item structs)
func allCleanFieldNames(fields []FieldSpec) bool {
	if len(fields) < 2 {
		return false
	}

	allDelegate := true
	for _, f := range fields {
		if strings.ContainsAny(f.Name, "()[]") {
			return false
		}
		if f.Type != "delegate" {
			allDelegate = false
		}
	}
	return !allDelegate
}

// extractFieldsFromStatement processes a single statement, handling
// both expression statements (parcel.writeXxx) and if-statements.
func (l *parcelableListener) extractFieldsFromStatement(
	stmt javaparser.IStatementContext,
	condition string,
) []FieldSpec {
	// Check for if-statement.
	if stmt.IF() != nil {
		return l.extractFieldsFromIfStatement(stmt, condition)
	}

	// Check for try block: try { ... } catch/finally { ... }
	// Recurse into the try body to extract write calls.
	if stmt.TRY() != nil {
		l.notes = append(l.notes, "unproved try effects "+stmt.GetText())
		blk := stmt.Block()
		if blk != nil {
			return l.extractFieldsFromBlock(blk, condition)
		}
		return nil
	}

	// Check for synchronized block: synchronized(expr) { ... }
	// Recurse into the body to extract write calls.
	if stmt.SYNCHRONIZED() != nil {
		l.notes = append(l.notes, "unproved synchronization effects "+stmt.GetText())
		blk := stmt.Block()
		if blk != nil {
			return l.extractFieldsFromBlock(blk, condition)
		}
		return nil
	}

	// Check for expression statement: parcel.writeXxx(arg).
	exprStmt := stmt.GetStatementExpression()
	if exprStmt == nil {
		return nil
	}

	field := l.extractFieldFromExpression(exprStmt, condition)
	if field == nil {
		return nil
	}

	return []FieldSpec{*field}
}

// extractFieldsFromIfStatement handles conditional writes.
// It extracts the condition from the if-expression and recurses
// into the if-body.
func (l *parcelableListener) extractFieldsFromIfStatement(
	stmt javaparser.IStatementContext,
	parentCondition string,
) []FieldSpec {
	exprs := stmt.AllExpression()
	if len(exprs) == 0 {
		return nil
	}

	condExpr := exprs[0]
	if javaExpressionMayHaveEffects(condExpr) {
		l.notes = append(l.notes, "unproved condition evaluation "+condExpr.GetText())
	}
	condition := l.resolveCondition(condExpr, parentCondition)

	stmts := stmt.AllStatement()
	if len(stmts) == 0 {
		return nil
	}
	if l.exactWire && parentCondition == "" && l.packageName == "android.content.pm" && l.className == "ApplicationInfo" {
		dest := l.parcelDestination
		switch stmt.GetText() {
		case "if(storageUuid!=null){" + dest + ".writeInt(1);" + dest + ".writeLong(storageUuid.getMostSignificantBits());" + dest + ".writeLong(storageUuid.getLeastSignificantBits());}else{" + dest + ".writeInt(0);}":
			return []FieldSpec{{Name: "StorageUuid", Type: "nullable_uuid128"}}
		case "if(mAppClassNamesByProcess==null){" + dest + ".writeInt(0);}else{finalintsize=mAppClassNamesByProcess.size();" + dest + ".writeInt(size);for(inti=0;i<size;i++){" + dest + ".writeString(mAppClassNamesByProcess.keyAt(i));" + dest + ".writeString(mAppClassNamesByProcess.valueAt(i));}}":
			return []FieldSpec{{Name: "AppClassNamesByProcess", Type: "string16_entries"}}
		}
	}
	if l.exactWire && parentCondition == "" && l.packageName == "android.content.pm" && l.className == "SharedLibraryInfo" {
		dest := l.parcelDestination
		if stmt.GetText() == "if(mCodePaths!=null){"+dest+".writeInt(1);"+dest+".writeString8Array(mCodePaths.toArray(newString[mCodePaths.size()]));}else{"+dest+".writeInt(0);}" {
			return []FieldSpec{{Name: "CodePaths", Type: "flagged_string8_array"}}
		}
	}

	// The body of the if-statement is the first child statement.
	bodyStmt := stmts[0]

	// The body might be a block or a single statement.
	bodyBlock := bodyStmt.Block()
	if bodyBlock != nil {
		return l.extractFieldsFromBlock(bodyBlock, condition)
	}

	// Single statement (no braces).
	return l.extractFieldsFromStatement(bodyStmt, condition)
}

// resolveCondition determines the condition string for a conditional write.
// It looks for hasXxx() method calls and resolves them to mask expressions.
func (l *parcelableListener) resolveCondition(
	condExpr javaparser.IExpressionContext,
	parentCondition string,
) string {
	text := condExpr.GetText()

	// Look for hasXxx() calls in the condition.
	for methodName, maskConstant := range l.hasMethods {
		if !strings.Contains(text, methodName+"()") {
			continue
		}

		maskValue, ok := l.constants[maskConstant]
		if !ok {
			// Fall back to the method name if we can't resolve the mask value.
			return combineConditions(parentCondition, methodName)
		}

		return combineConditions(
			parentCondition,
			"FieldsMask & "+strconv.FormatInt(maskValue, 10),
		)
	}

	// Couldn't resolve to a known pattern; use the raw text.
	return combineConditions(parentCondition, text)
}

// extractFieldFromExpression attempts to extract a FieldSpec from
// an expression like parcel.writeXxx(mFieldName).
func (l *parcelableListener) extractFieldFromExpression(
	expr javaparser.IExpressionContext,
	condition string,
) *FieldSpec {
	// The expression must be a method call on a member: expr.methodCall()
	memberRef, ok := expr.(*javaparser.MemberReferenceExpressionContext)
	if !ok {
		return nil
	}

	mc := memberRef.MethodCall()
	if mc == nil {
		return nil
	}

	id := mc.Identifier()
	if id == nil {
		return nil
	}

	methodName := id.GetText()
	if l.exactWire && l.packageName == "android.content.pm" && l.className == "ApplicationInfo" {
		switch expr.GetText() {
		case l.parcelDestination + ".writeSparseArray((SparseArray)splitDependencies)":
			return &FieldSpec{Name: "SplitDependencies", Type: "sparse_int32_arrays", Condition: condition}
		case "sForBoolean.parcel(requestRawExternalStorageAccess," + l.parcelDestination + ",parcelableFlags)":
			return &FieldSpec{Name: "RequestRawExternalStorageAccess", Type: "nullable_parcelled_bool", Condition: condition}
		case l.parcelDestination + ".writeTypedList(sharedLibraryInfos)":
			return l.bindDeclaredCreator("SharedLibraryInfos", "typed_list", "SharedLibraryInfo", condition)
		case l.parcelDestination + ".writeTypedList(optionalSharedLibraryInfos)":
			return l.bindDeclaredCreator("OptionalSharedLibraryInfos", "typed_list", "SharedLibraryInfo", condition)
		}
	}
	if l.exactWire && l.packageName == "android.content.pm" && l.className == "SharedLibraryInfo" {
		switch expr.GetText() {
		case l.parcelDestination + ".writeParcelable(mDeclaringPackage,flags)":
			return l.bindDeclaredCreator("DeclaringPackage", "named_parcelable", "VersionedPackage", condition)
		case l.parcelDestination + ".writeList(mDependentPackages)":
			return l.bindDeclaredCreator("DependentPackages", "value_parcelable_list", "VersionedPackage", condition)
		case l.parcelDestination + ".writeTypedList(mDependencies)":
			return l.bindDeclaredCreator("Dependencies", "typed_list", "SharedLibraryInfo", condition)
		case l.parcelDestination + ".writeParcelableList(mOptionalDependentPackages,flags)":
			return l.bindDeclaredCreator("OptionalDependentPackages", "named_parcelable_list", "VersionedPackage", condition)
		}
	}
	if methodName == "parcel" && l.stringSetParcellers[memberRef.Expression().GetText()] && mc.Arguments() != nil {
		if list := mc.Arguments().ExpressionList(); list != nil {
			args := list.AllExpression()
			if len(args) == 3 && args[1].GetText() == l.parcelDestination && l.provedJavaWriterValue(args[0], false) {
				return &FieldSpec{Name: deriveFieldName(args[0].GetText()), Type: "string16_set", Condition: condition}
			}
		}
	}

	// Delegation: mFoo.writeToParcel(dest, flags) means the field mFoo
	// is itself a Parcelable whose wire format is written inline (no
	// nullable wrapper). Unlike writeTypedObject which adds a non-null
	// int32 marker, delegation writes the inner data directly.
	//
	// Static helper: TextUtils.writeToParcel(text, dest, flags) passes
	// the field as the first argument. Detected by uppercase receiver
	// (class name) and 3+ arguments.
	if methodName == "writeToParcel" {
		receiverText := memberRef.Expression().GetText()

		args := mc.Arguments()
		argCount := 0
		if args != nil && args.ExpressionList() != nil {
			argCount = len(args.ExpressionList().AllExpression())
		}

		if javaExpressionMayHaveEffects(memberRef.Expression()) {
			l.notes = append(l.notes, "unproved delegate receiver evaluation "+receiverText)
		}
		if argCount != 0 {
			for _, arg := range args.ExpressionList().AllExpression() {
				if javaExpressionMayHaveEffects(arg) {
					l.notes = append(l.notes, "unproved delegate argument evaluation "+arg.GetText())
				}
			}
		}

		destinationIndex := 0
		staticHelper := argCount >= 3 && len(receiverText) > 0 && unicode.IsUpper(rune(receiverText[0]))
		if staticHelper {
			destinationIndex = 1
		}
		if l.parcelDestination == "" || argCount <= destinationIndex ||
			args.ExpressionList().Expression(destinationIndex).GetText() != l.parcelDestination {
			l.notes = append(l.notes, "unproved Parcel destination "+expr.GetText())
		}

		if staticHelper {
			// Static helper: first argument is the field being serialized.
			fieldName := deriveFieldName(args.ExpressionList().AllExpression()[0].GetText())
			// TextUtils.writeToParcel writes a CharSequence -- use a
			// dedicated spec type so the codegen can skip it.
			specType := "delegate"
			if receiverText == "TextUtils" {
				specType = "char_sequence"
			}
			return &FieldSpec{
				Name:         fieldName,
				Type:         specType,
				DelegateType: receiverText,
				Condition:    condition,
			}
		}

		fieldName := deriveFieldName(receiverText)
		// Use collected field type declarations to resolve the delegate
		// type when the field name differs from the type (e.g., mSmallIcon
		// is declared as type Icon -> DelegateType = "Icon").
		delegateType := l.fieldTypes[fieldName]
		field := &FieldSpec{
			Name: fieldName, Type: "delegate", DelegateType: delegateType, Condition: condition,
		}
		l.bindWireValue(field, memberRef.Expression(), JavaParcelWriter(argCount))
		return field
	}

	specType, known := javaWriteMethodToSpecType[methodName]
	if methodName == "writeString8Array" && !l.exactWire {
		known = false
	}
	if !known {
		// Unknown write method; treat as opaque if it starts with "write".
		if !strings.HasPrefix(methodName, "write") {
			return nil
		}
		specType = "opaque"
	}

	if methodName == "writeParcelable" || specType == "opaque" {
		l.notes = append(l.notes, "uncertain "+expr.GetText())
	}
	if l.parcelDestination == "" || memberRef.Expression().GetText() != l.parcelDestination {
		l.notes = append(l.notes, "unproved Parcel destination "+expr.GetText())
	}
	// Extract the first argument text to derive the field name.
	args := mc.Arguments()
	if args == nil {
		return nil
	}

	exprList := args.ExpressionList()
	if exprList == nil {
		return nil
	}

	allExprs := exprList.AllExpression()
	if len(allExprs) == 0 {
		return nil
	}

	for i, arg := range allExprs {
		if javaExpressionMayHaveEffects(arg) {
			l.notes = append(l.notes, "unproved argument evaluation "+arg.GetText())
		}
		if !l.provedJavaWriterValue(arg, i == 0 && methodName == "writeInt") {
			l.notes = append(l.notes, "unproved argument origin "+arg.GetText())
		}
	}

	argText := allExprs[0].GetText()

	// Handle ternary in the first argument:
	//   writeInt(mFoo ? 1 : 0)  → bool field "Foo" (boolean-as-int)
	//   writeTypedObject(cond ? val : null) → field from non-null branch
	if ternary, ok := allExprs[0].(*javaparser.TernaryExpressionContext); ok {
		l.notes = append(l.notes, "ternary "+allExprs[0].GetText())
		falseText := ternary.Expression(2).GetText()
		if falseText == "null" {
			// Nullable pass-through: cond ? value : null.
			// The true branch is the actual field being written.
			trueText := ternary.Expression(1).GetText()
			field := &FieldSpec{Name: deriveFieldName(trueText), Type: specType, Condition: condition}
			if methodName == "writeTypedObject" {
				l.bindWireValue(field, ternary.Expression(1), JavaParcelWriterWithFlags)
			}
			return field
		}
		// Literal branches (e.g., mFoo ? 1 : 0): boolean-as-int.
		condText := ternary.Expression(0).GetText()
		return &FieldSpec{
			Name:      deriveFieldName(condText),
			Type:      "bool",
			Condition: condition,
		}
	}

	fieldName := deriveFieldName(argText)
	if strings.Contains(fieldName, "(") {
		l.notes = append(l.notes, "expression-derived field "+fieldName)
	}

	field := &FieldSpec{Name: fieldName, Type: specType, Condition: condition}
	if methodName == "writeTypedObject" {
		l.bindWireValue(field, allExprs[0], JavaParcelWriterWithFlags)
	}
	return field
}

// isStaticMethod checks whether a method declaration has the static modifier.
// Static writeToParcel overloads (e.g., ComponentName.writeToParcel(ComponentName c, Parcel out))
// are helper methods, not the instance serialization method we need.
func isStaticMethod(ctx *javaparser.MethodDeclarationContext) bool {
	// MethodDeclaration -> MemberDeclaration -> ClassBodyDeclaration
	memberCtx := ctx.GetParent()
	if memberCtx == nil {
		return false
	}

	classBodyDecl, ok := memberCtx.GetParent().(*javaparser.ClassBodyDeclarationContext)
	if !ok {
		return false
	}

	for _, mod := range classBodyDecl.AllModifier() {
		coiMod := mod.ClassOrInterfaceModifier()
		if coiMod == nil {
			continue
		}
		if coiMod.STATIC() != nil {
			return true
		}
	}
	return false
}

// isStaticFinal checks whether a field declaration has static and final modifiers.
func isStaticFinal(ctx *javaparser.FieldDeclarationContext) bool {
	// FieldDeclaration -> MemberDeclaration -> ClassBodyDeclaration
	memberCtx := ctx.GetParent()
	if memberCtx == nil {
		return false
	}

	classBodyDecl, ok := memberCtx.GetParent().(*javaparser.ClassBodyDeclarationContext)
	if !ok {
		return false
	}

	var hasStatic, hasFinal bool
	for _, mod := range classBodyDecl.AllModifier() {
		coiMod := mod.ClassOrInterfaceModifier()
		if coiMod == nil {
			continue
		}

		switch {
		case coiMod.STATIC() != nil:
			hasStatic = true
		case coiMod.FINAL() != nil:
			hasFinal = true
		}
	}

	return hasStatic && hasFinal
}

// extractMaskConstant extracts a mask constant name from text like
// "(mFieldsMask&HAS_ALTITUDE_MASK)!=0".
func extractMaskConstant(text string) string {
	// Look for "mFieldsMask&CONSTANT" or "mFieldsMask & CONSTANT" patterns.
	// The text from GetText() has no spaces.
	idx := strings.Index(text, "mFieldsMask&")
	if idx < 0 {
		return ""
	}

	rest := text[idx+len("mFieldsMask&"):]

	// Extract the constant name (uppercase letters, digits, underscores).
	var name strings.Builder
	for _, ch := range rest {
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', ch == '_':
			name.WriteRune(ch)
		default:
			if name.Len() > 0 {
				return name.String()
			}
			return ""
		}
	}

	return name.String()
}

// parseIntExpression evaluates simple integer constant expressions like
// "1", "1<<0", "1<<3", "0x04000000".
func parseIntExpression(text string) int64 {
	text = strings.TrimSpace(text)

	// Handle shift expressions: "1 << N"
	if parts := strings.SplitN(text, "<<", 2); len(parts) == 2 {
		base := parseIntLiteral(strings.TrimSpace(parts[0]))
		shift := parseIntLiteral(strings.TrimSpace(parts[1]))
		return base << uint(shift)
	}

	return parseIntLiteral(text)
}

// parseIntLiteral parses a single integer literal (decimal or hex).
func parseIntLiteral(text string) int64 {
	text = strings.TrimSpace(text)

	if strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X") {
		v, err := strconv.ParseInt(text[2:], 16, 64)
		if err != nil {
			return 0
		}
		return v
	}

	v, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// combineConditions joins a parent condition with a new condition using " && ".
func combineConditions(parent, child string) string {
	if parent == "" {
		return child
	}
	return parent + " && " + child
}

// extractSimpleTypeName extracts the simple class name from a Java type
// expression like "Icon", "List<Foo>", "android.app.Icon" -> "Icon".
func extractSimpleTypeName(text string) string {
	// Strip generic parameters.
	if idx := strings.IndexByte(text, '<'); idx != -1 {
		text = text[:idx]
	}
	// Strip array brackets.
	if idx := strings.IndexByte(text, '['); idx != -1 {
		text = text[:idx]
	}
	// Take last segment of qualified name.
	if idx := strings.LastIndexByte(text, '.'); idx != -1 {
		text = text[idx+1:]
	}
	return text
}

// javaExpressionMayHaveEffects detects evaluation not proven by the wire extractor.
//
// Example: fetch(dest).mId contains a method call even though the field is mId.
func javaExpressionMayHaveEffects(node antlr.Tree) bool {
	switch n := node.(type) {
	case *javaparser.MethodCallContext, *javaparser.ObjectCreationExpressionContext,
		*javaparser.PostIncrementDecrementOperatorExpressionContext:
		return true
	case *javaparser.UnaryOperatorExpressionContext:
		if op := n.GetPrefix(); op != nil && (op.GetText() == "++" || op.GetText() == "--") {
			return true
		}
	case *javaparser.BinaryOperatorExpressionContext:
		if op := n.GetBop(); op != nil && strings.HasSuffix(op.GetText(), "=") {
			switch op.GetText() {
			case "==", "!=", "<=", ">=":
			default:
				return true
			}
		}
	}
	for i := range node.GetChildCount() {
		if javaExpressionMayHaveEffects(node.GetChild(i)) {
			return true
		}
	}
	return false
}

// javaLocalHasInitializer reports a declaration whose value is not modeled.
//
// Example: both a constant header and a division initializer require sideband evidence.
func javaLocalHasInitializer(local javaparser.ILocalVariableDeclarationContext) bool {
	if local.Expression() != nil {
		return true
	}
	if decls := local.VariableDeclarators(); decls != nil {
		for _, decl := range decls.AllVariableDeclarator() {
			if decl.VariableInitializer() != nil {
				return true
			}
		}
	}
	return false
}

// isStaticField distinguishes class storage from the parcelable instance.
//
// Example: a static header is not a mutable instance field.
func isStaticField(body javaparser.IClassBodyDeclarationContext) bool {
	for _, mod := range body.AllModifier() {
		if mod.GetText() == "static" {
			return true
		}
	}
	return false
}

// recordJavaWriterBindings collects names that cannot be attributed to fields.
//
// Example: a writer formal shadowing mId is not the instance's mId.
func recordJavaWriterBindings(node antlr.Tree, names map[string]bool) {
	if id, ok := node.(*javaparser.VariableDeclaratorIdContext); ok {
		names[id.GetText()] = true
	}
	for _, child := range node.GetChildren() {
		recordJavaWriterBindings(child, names)
	}
}

// provedJavaWriterValue recognizes literal or direct instance values only.
//
// Example: this.mId qualifies even if a writer local shadows mId.
func (l *parcelableListener) provedJavaWriterValue(
	expr javaparser.IExpressionContext,
	allowIntLiteral bool,
) bool {
	if allowIntLiteral && isJavaParcelIntLiteral(expr.GetText()) {
		return true
	}
	switch node := expr.(type) {
	case *javaparser.PrimaryExpressionContext:
		primary, ok := node.Primary().(*javaparser.PrimaryContext)
		if !ok {
			return false
		}
		if id := primary.Identifier(); id != nil {
			name := id.GetText()
			return l.instanceFields[name] && !l.writerBindings[name]
		}
	case *javaparser.MemberReferenceExpressionContext:
		name, ok := strings.CutPrefix(node.GetText(), "this.")
		return ok && l.instanceFields[name]
	}
	return false
}

// isJavaParcelableEntrypoint identifies the instance Parcelable signature.
//
// Example: a wider writeToParcelImpl helper may win legacy projection but cannot enroll.
func isJavaParcelableEntrypoint(method *javaparser.MethodDeclarationContext) bool {
	return javaParcelWriterSignature(method) == JavaParcelWriterWithFlags
}

// javaParcelWriterSignature identifies the two supported direct instance writer signatures.
//
// Example: WindowLayout.writeToParcel(Parcel) is a body writer, not a Parcelable entrypoint.
func javaParcelWriterSignature(method *javaparser.MethodDeclarationContext) JavaParcelWriter {
	if method.Identifier() == nil || method.TypeTypeOrVoid() == nil ||
		method.Identifier().GetText() != "writeToParcel" || method.TypeTypeOrVoid().GetText() != "void" {
		return JavaParcelWriterUnknown
	}
	params := method.FormalParameters()
	if params == nil || params.ReceiverParameter() != nil {
		return JavaParcelWriterUnknown
	}
	first := params.FormalParameter()
	if first == nil || first.TypeType() == nil || first.VariableDeclaratorId() == nil ||
		first.ELLIPSIS() != nil || len(first.VariableDeclaratorId().AllLBRACK()) != 0 {
		return JavaParcelWriterUnknown
	}
	switch first.TypeType().GetText() {
	case "Parcel", "android.os.Parcel":
	default:
		return JavaParcelWriterUnknown
	}
	lists := params.AllFormalParameterList()
	if len(lists) == 0 {
		return JavaParcelWriterBody
	}
	if len(lists) != 1 {
		return JavaParcelWriterUnknown
	}
	tail := lists[0].AllFormalParameter()
	if len(tail) == 1 && tail[0].TypeType() != nil &&
		tail[0].TypeType().GetText() == "int" && tail[0].VariableDeclaratorId() != nil &&
		tail[0].ELLIPSIS() == nil && len(tail[0].VariableDeclaratorId().AllLBRACK()) == 0 {
		return JavaParcelWriterWithFlags
	}
	return JavaParcelWriterUnknown
}

// isJavaParcelIntLiteral accepts only in-range wire literals Go emits as decimal int32.
//
// Example: Java octal 010 and suffixed 8L do not use this codec.
func isJavaParcelIntLiteral(text string) bool {
	digits := strings.TrimPrefix(text, "-")
	if len(digits) == 0 || (len(digits) > 1 && digits[0] == '0') {
		return false
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return false
		}
	}
	_, err := strconv.ParseInt(text, 10, 32)
	return err == nil
}
