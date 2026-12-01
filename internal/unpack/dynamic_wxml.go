package unpack

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"
)

type wxmlExprAttr struct {
	Name  string
	Value string
	Bool  bool
}

type wxmlExprNode struct {
	Tag      string
	Text     string
	Attrs    []wxmlExprAttr
	Children []*wxmlExprNode
}

type wxmlExprAnalyzer struct {
	z     []interface{}
	nodes map[string]*wxmlExprNode
	funcs map[string]*ast.FunctionLiteral
}

func decompileDynamicWxml(path, funcSource string, vm *goja.Runtime) (string, error) {
	fn, gzName, err := selectTemplateFunction(funcSource, path)
	if err != nil {
		return "", err
	}
	z, err := readTemplateOps(vm, gzName)
	if err != nil {
		return "", err
	}

	root := &wxmlExprNode{Tag: "__root__"}
	rootName := functionRootName(fn, 2)
	if rootName == "" {
		return "", fmt.Errorf("template root parameter not found")
	}

	analyzer := &wxmlExprAnalyzer{
		z:     z,
		nodes: make(map[string]*wxmlExprNode),
		funcs: make(map[string]*ast.FunctionLiteral),
	}
	if err := analyzer.analyzeStatements(fn.Body.List, map[string]*wxmlExprNode{rootName: root}); err != nil {
		return "", err
	}
	return renderWxmlExprNode(root, 0), nil
}

func selectTemplateFunction(source, targetPath string) (*ast.FunctionLiteral, string, error) {
	program, err := parser.ParseFile(nil, "", "("+source+")", 0)
	if err != nil {
		return nil, "", fmt.Errorf("parse template function: %w", err)
	}
	if len(program.Body) == 0 {
		return nil, "", fmt.Errorf("empty template function")
	}
	stmt, ok := program.Body[0].(*ast.ExpressionStatement)
	if !ok {
		return nil, "", fmt.Errorf("unexpected template expression")
	}
	fn, ok := stmt.Expression.(*ast.FunctionLiteral)
	if !ok {
		return nil, "", fmt.Errorf("template source is not a function")
	}

	funcs := make(map[string]*ast.FunctionLiteral)
	pathIndexes := make(map[string]int)

	for _, statement := range fn.Body.List {
		varStmt, ok := statement.(*ast.VariableStatement)
		if !ok {
			continue
		}
		for _, binding := range varStmt.List {
			name := bindingName(binding)
			if name == "" || binding.Initializer == nil {
				continue
			}
			switch init := binding.Initializer.(type) {
			case *ast.FunctionLiteral:
				funcs[name] = init
			case *ast.ArrayLiteral:
				for i, value := range init.Value {
					path, ok := exprString(value)
					if ok {
						path = strings.TrimPrefix(path, "./")
						pathIndexes[path] = i
					}
				}
			}
		}
	}

	targetIndex, ok := pathIndexes[targetPath]
	if !ok {
		return nil, "", fmt.Errorf("template path not found: %s", targetPath)
	}

	for _, statement := range fn.Body.List {
		exprStmt, ok := statement.(*ast.ExpressionStatement)
		if !ok {
			continue
		}
		assign, ok := exprStmt.Expression.(*ast.AssignExpression)
		if !ok {
			continue
		}
		left, ok := assign.Left.(*ast.BracketExpression)
		if !ok || identName(left.Left) != "e_" {
			continue
		}
		indexExpr, ok := left.Member.(*ast.BracketExpression)
		if !ok || identName(indexExpr.Left) != "x" {
			continue
		}
		index, ok := exprInt(indexExpr.Member)
		if !ok || index != targetIndex {
			continue
		}
		obj, ok := assign.Right.(*ast.ObjectLiteral)
		if !ok {
			continue
		}
		for _, prop := range obj.Value {
			keyed, ok := prop.(*ast.PropertyKeyed)
			if !ok {
				continue
			}
			key, ok := exprString(keyed.Key)
			if !ok || key != "f" {
				continue
			}
			moduleName := identName(keyed.Value)
			module := funcs[moduleName]
			if module == nil {
				return nil, "", fmt.Errorf("template function %s not found", moduleName)
			}
			gzName, err := templateOpsName(module)
			if err != nil {
				return nil, "", err
			}
			return module, gzName, nil
		}
	}

	return nil, "", fmt.Errorf("template module mapping not found for %s", targetPath)
}

func templateOpsName(fn *ast.FunctionLiteral) (string, error) {
	for _, statement := range fn.Body.List {
		varStmt, ok := statement.(*ast.VariableStatement)
		if !ok {
			continue
		}
		for _, binding := range varStmt.List {
			if bindingName(binding) != "z" || binding.Initializer == nil {
				continue
			}
			call, ok := binding.Initializer.(*ast.CallExpression)
			if !ok {
				continue
			}
			name := identName(call.Callee)
			if strings.HasPrefix(name, "gz$") {
				return name, nil
			}
		}
	}
	return "", fmt.Errorf("template ops function not found")
}

func readTemplateOps(vm *goja.Runtime, gzName string) ([]interface{}, error) {
	wxmlGlobal := vm.Get("__WXML_GLOBAL__")
	if wxmlGlobal == nil || goja.IsUndefined(wxmlGlobal) || goja.IsNull(wxmlGlobal) {
		return nil, fmt.Errorf("__WXML_GLOBAL__ is unavailable")
	}
	cached := wxmlGlobal.ToObject(vm).Get("ops_cached")
	if cached == nil || goja.IsUndefined(cached) || goja.IsNull(cached) {
		return nil, fmt.Errorf("template ops cache is unavailable")
	}
	cacheKey := gzName
	value := cached.ToObject(vm).Get(cacheKey)
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		if strings.HasPrefix(cacheKey, "gz$") {
			cacheKey = strings.TrimPrefix(cacheKey, "gz")
			value = cached.ToObject(vm).Get(cacheKey)
		}
	}
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return nil, fmt.Errorf("template ops not found: %s", cacheKey)
	}
	exported := value.Export()
	z, ok := exported.([]interface{})
	if !ok {
		return nil, fmt.Errorf("unexpected template ops type %T", exported)
	}
	return z, nil
}

func functionRootName(fn *ast.FunctionLiteral, index int) string {
	if fn.ParameterList == nil || len(fn.ParameterList.List) <= index {
		return ""
	}
	return bindingName(fn.ParameterList.List[index])
}

func (a *wxmlExprAnalyzer) analyzeStatements(statements []ast.Statement, fake map[string]*wxmlExprNode) error {
	for _, statement := range statements {
		if err := a.analyzeStatement(statement, fake); err != nil {
			return err
		}
	}
	return nil
}

func (a *wxmlExprAnalyzer) analyzeStatement(statement ast.Statement, fake map[string]*wxmlExprNode) error {
	switch stmt := statement.(type) {
	case *ast.VariableStatement:
		for _, binding := range stmt.List {
			name := bindingName(binding)
			if name == "" || binding.Initializer == nil {
				continue
			}
			call, ok := binding.Initializer.(*ast.CallExpression)
			if !ok {
				if fn, ok := binding.Initializer.(*ast.FunctionLiteral); ok {
					a.funcs[name] = fn
				}
				continue
			}
			switch identName(call.Callee) {
			case "_n":
				tag, _ := callString(call, 0)
				a.nodes[name] = &wxmlExprNode{Tag: tag}
			case "_v":
				a.nodes[name] = &wxmlExprNode{Tag: "block"}
			case "_o":
				index, _ := callInt(call, 0)
				text, _ := a.restoreZAt(index, false)
				a.nodes[name] = &wxmlExprNode{Tag: "__text__", Text: text}
			case "_oz":
				index, _ := callInt(call, 1)
				text, _ := a.restoreZAt(index, false)
				a.nodes[name] = &wxmlExprNode{Tag: "__text__", Text: text}
			case "_mz", "_m":
				node, err := a.materialNode(call)
				if err != nil {
					return err
				}
				a.nodes[name] = node
			}
		}
	case *ast.ExpressionStatement:
		call, ok := stmt.Expression.(*ast.CallExpression)
		if !ok {
			return nil
		}
		switch identName(call.Callee) {
		case "_":
			parent := argIdent(call, 0)
			child := argIdent(call, 1)
			if childNode := a.nodes[child]; childNode != nil {
				a.appendNode(parent, childNode, fake)
			}
		case "_rz":
			nodeName := argIdent(call, 1)
			attrName, _ := callString(call, 2)
			index, _ := callInt(call, 3)
			value, _ := a.restoreZAt(index, false)
			if node := a.nodes[nodeName]; node != nil {
				setWxmlAttr(node, attrName, value)
			}
		case "_2z":
			if err := a.applyLoop(call, fake); err != nil {
				return err
			}
		}
	case *ast.IfStatement:
		return a.analyzeIf(stmt, fake)
	}
	return nil
}

func (a *wxmlExprAnalyzer) materialNode(call *ast.CallExpression) (*wxmlExprNode, error) {
	tag, _ := callString(call, 1)
	node := &wxmlExprNode{Tag: tag}
	if len(call.ArgumentList) <= 2 {
		return node, nil
	}
	attrs, ok := call.ArgumentList[2].(*ast.ArrayLiteral)
	if !ok {
		return node, nil
	}

	base := 0
	for i := 0; i+1 < len(attrs.Value); i += 2 {
		name, ok := exprString(attrs.Value[i])
		if !ok {
			continue
		}
		offset, ok := exprInt(attrs.Value[i+1])
		if !ok {
			continue
		}
		index := base + offset
		if index < 0 {
			setWxmlBoolAttr(node, name)
		} else {
			value, err := a.restoreZAt(index, false)
			if err != nil {
				return nil, err
			}
			setWxmlAttr(node, name, value)
			if base == 0 {
				base = offset
			}
		}
	}
	return node, nil
}

func (a *wxmlExprAnalyzer) applyLoop(call *ast.CallExpression, fake map[string]*wxmlExprNode) error {
	dataIndex, _ := callInt(call, 1)
	genName := argIdent(call, 2)
	nodeName := argIdent(call, 6)
	node := a.nodes[nodeName]
	if node == nil {
		return nil
	}
	dataValue, err := a.restoreZAt(dataIndex, false)
	if err != nil {
		return err
	}
	setWxmlAttr(node, "wx:for", dataValue)
	if itemName, _ := callString(call, 7); itemName != "" && itemName != "item" {
		setWxmlAttr(node, "wx:for-item", itemName)
	}
	if indexName, _ := callString(call, 8); indexName != "" && indexName != "index" {
		setWxmlAttr(node, "wx:for-index", indexName)
	}
	if key, _ := callString(call, 9); key != "" {
		setWxmlAttr(node, "wx:key", key)
	}

	gen := a.funcs[genName]
	if gen == nil {
		return nil
	}
	rootName := functionRootName(gen, 2)
	if rootName == "" {
		return nil
	}
	nextFake := cloneWxmlRoots(fake)
	nextFake[rootName] = node
	return a.analyzeStatements(gen.Body.List, nextFake)
}

func (a *wxmlExprAnalyzer) analyzeIf(stmt *ast.IfStatement, fake map[string]*wxmlExprNode) error {
	parentName := firstAssignedObject(stmt.Consequent)
	if parentName == "" {
		return nil
	}
	parentNode := a.nodes[parentName]
	if parentNode == nil {
		return nil
	}

	condition, err := a.ifCondition(stmt.Test)
	if err != nil {
		return err
	}
	ifNode := &wxmlExprNode{Tag: "block"}
	setWxmlAttr(ifNode, "wx:if", condition)
	nextFake := cloneWxmlRoots(fake)
	nextFake[parentName] = ifNode
	if err := analyzeStatementList(a, stmt.Consequent, nextFake); err != nil {
		return err
	}
	parentNode.Children = append(parentNode.Children, ifNode)

	alternate := stmt.Alternate
	for alternate != nil {
		switch alt := alternate.(type) {
		case *ast.IfStatement:
			condition, err := a.ifCondition(alt.Test)
			if err != nil {
				return err
			}
			elifNode := &wxmlExprNode{Tag: "block"}
			setWxmlAttr(elifNode, "wx:elif", condition)
			nextFake := cloneWxmlRoots(fake)
			nextFake[parentName] = elifNode
			if err := analyzeStatementList(a, alt.Consequent, nextFake); err != nil {
				return err
			}
			parentNode.Children = append(parentNode.Children, elifNode)
			alternate = alt.Alternate
		case *ast.BlockStatement:
			elseNode := &wxmlExprNode{Tag: "block"}
			setWxmlBoolAttr(elseNode, "wx:else")
			nextFake := cloneWxmlRoots(fake)
			nextFake[parentName] = elseNode
			if err := a.analyzeStatements(alt.List, nextFake); err != nil {
				return err
			}
			parentNode.Children = append(parentNode.Children, elseNode)
			alternate = nil
		default:
			alternate = nil
		}
	}
	return nil
}

func (a *wxmlExprAnalyzer) ifCondition(expr ast.Expression) (string, error) {
	call, ok := expr.(*ast.CallExpression)
	if !ok || identName(call.Callee) != "_oz" {
		return "", fmt.Errorf("unsupported condition expression")
	}
	index, _ := callInt(call, 1)
	return a.restoreZAt(index, false)
}

func analyzeStatementList(analyzer *wxmlExprAnalyzer, statement ast.Statement, fake map[string]*wxmlExprNode) error {
	switch stmt := statement.(type) {
	case *ast.BlockStatement:
		return analyzer.analyzeStatements(stmt.List, fake)
	default:
		return analyzer.analyzeStatement(statement, fake)
	}
}

func (a *wxmlExprAnalyzer) appendNode(parentName string, child *wxmlExprNode, fake map[string]*wxmlExprNode) {
	if parent := fake[parentName]; parent != nil {
		parent.Children = append(parent.Children, child)
		return
	}
	if parent := a.nodes[parentName]; parent != nil {
		parent.Children = append(parent.Children, child)
	}
}

func (a *wxmlExprAnalyzer) restoreZAt(index int, withScope bool) (string, error) {
	if index < 0 || index >= len(a.z) {
		return "", fmt.Errorf("template op index out of range: %d", index)
	}
	return restoreWxmlValue(a.z[index], withScope)
}

func restoreWxmlValue(value interface{}, withScope bool) (string, error) {
	ops, ok := value.([]interface{})
	if !ok || len(ops) == 0 {
		return "", fmt.Errorf("unexpected template op %T", value)
	}
	code, ok := numberValue(ops[0])
	if !ok {
		// Some compiler versions wrap the opcode in another array.
		if first, firstOK := ops[0].([]interface{}); firstOK && len(first) > 0 {
			code, ok = numberValue(first[0])
		}
	}
	if !ok {
		return "", fmt.Errorf("invalid template opcode in %#v", ops)
	}

	switch code {
	case 3:
		if len(ops) < 2 {
			return "", nil
		}
		text := fmt.Sprint(ops[1])
		if withScope {
			return quoteWxmlString(text), nil
		}
		return text, nil
	case 1:
		if len(ops) < 2 {
			return "", fmt.Errorf("literal opcode has no operand")
		}
		literal := wxonValue(ops[1])
		return wrapWxmlScope(literal, withScope), nil
	case 11:
		parts := make([]string, 0, len(ops)-1)
		for _, part := range ops[1:] {
			restored, err := restoreWxmlValue(part, true)
			if err != nil {
				return "", err
			}
			parts = append(parts, restored)
		}
		return wrapWxmlScope(strings.Join(parts, "+"), withScope), nil
	}

	op, ok := ops[0].([]interface{})
	if !ok || len(op) == 0 {
		return "", fmt.Errorf("unsupported template opcode %d", code)
	}
	opCode, _ := numberValue(op[0])
	switch opCode {
	case 2:
		return restoreOperator(op, ops[1:], withScope)
	case 4:
		if len(ops) < 2 {
			return "", nil
		}
		return restoreWxmlValue(ops[1], true)
	case 5:
		return restoreArray(ops[1:], withScope)
	case 6:
		if len(ops) < 3 {
			return "", nil
		}
		left, err := restoreWxmlValue(ops[1], true)
		if err != nil {
			return "", err
		}
		member, err := restoreWxmlValue(ops[2], true)
		if err != nil {
			return "", err
		}
		if isWxmlIdentifier(member) {
			return wrapWxmlScope(left+"."+member, withScope), nil
		}
		return wrapWxmlScope(left+"["+member+"]", withScope), nil
	case 7:
		if len(ops) < 2 {
			return "", nil
		}
		pathOp, ok := ops[1].([]interface{})
		if !ok || len(pathOp) < 2 {
			return "", nil
		}
		path := fmt.Sprint(pathOp[1])
		return wrapWxmlScope(path, withScope), nil
	case 8, 9, 10, 12:
		return wxonValue(ops), nil
	default:
		return wxonValue(ops), nil
	}
}

func restoreOperator(op []interface{}, args []interface{}, withScope bool) (string, error) {
	if len(op) < 2 || len(args) < 1 {
		return "", nil
	}
	operator := fmt.Sprint(op[1])
	switch operator {
	case "?:", "if":
		if len(args) < 3 {
			return "", nil
		}
		test, err := restoreWxmlValue(args[0], true)
		if err != nil {
			return "", err
		}
		yes, err := restoreWxmlValue(args[1], true)
		if err != nil {
			return "", err
		}
		no, err := restoreWxmlValue(args[2], true)
		if err != nil {
			return "", err
		}
		return wrapWxmlScope("("+test+"?"+yes+":"+no+")", withScope), nil
	case "!", "~":
		operand, err := restoreWxmlValue(args[0], true)
		if err != nil {
			return "", err
		}
		return wrapWxmlScope("("+operator+operand+")", withScope), nil
	case "-":
		if len(args) == 1 {
			operand, err := restoreWxmlValue(args[0], true)
			if err != nil {
				return "", err
			}
			return wrapWxmlScope("(-"+operand+")", withScope), nil
		}
	}

	if len(args) < 2 {
		return "", nil
	}
	left, err := restoreWxmlValue(args[0], true)
	if err != nil {
		return "", err
	}
	right, err := restoreWxmlValue(args[1], true)
	if err != nil {
		return "", err
	}
	return wrapWxmlScope("("+left+operator+right+")", withScope), nil
}

func restoreArray(args []interface{}, withScope bool) (string, error) {
	if len(args) == 0 {
		return "[]", nil
	}
	if len(args) == 1 {
		value, err := restoreWxmlValue(args[0], true)
		return "[" + value + "]", err
	}
	left, err := restoreWxmlValue(args[0], true)
	if err != nil {
		return "", err
	}
	right, err := restoreWxmlValue(args[1], true)
	if err != nil {
		return "", err
	}
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if strings.HasPrefix(left, "[") && strings.HasSuffix(left, "]") {
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(left, "["), "]"))
		if inner == "" {
			return "[" + right + "]", nil
		}
		return "[" + inner + "," + right + "]", nil
	}
	return wrapWxmlScope("[..."+left+","+right+"]", withScope), nil
}

func wrapWxmlScope(value string, withScope bool) string {
	if withScope {
		return value
	}
	if strings.HasPrefix(value, "{{") && strings.HasSuffix(value, "}}") {
		return value
	}
	return "{{" + value + "}}"
}

func wxonValue(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case string:
		return quoteWxmlString(v)
	case bool:
		if v {
			return "true"
		}
		return "false"
	case []interface{}:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, wxonValue(item))
		}
		return "[" + strings.Join(parts, ",") + "]"
	case map[string]interface{}:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sortStrings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, key+":"+wxonValue(v[key]))
		}
		return "{" + strings.Join(parts, ",") + "}"
	default:
		if n, ok := numberValue(v); ok {
			return strconv.Itoa(n)
		}
		return fmt.Sprint(v)
	}
}

func quoteWxmlString(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "'", "\\'")
	return "'" + value + "'"
}

func isWxmlIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for i, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func renderWxmlExprNode(node *wxmlExprNode, depth int) string {
	switch node.Tag {
	case "__root__":
		var b strings.Builder
		for _, child := range node.Children {
			b.WriteString(renderWxmlExprNode(child, depth))
		}
		return b.String()
	case "__text__":
		return node.Text
	case "block":
		if len(node.Attrs) == 0 {
			var b strings.Builder
			for _, child := range node.Children {
				b.WriteString(renderWxmlExprNode(child, depth))
			}
			return b.String()
		}
	}

	indent := strings.Repeat("\t", depth)
	var b strings.Builder
	b.WriteString(indent)
	b.WriteString("<")
	b.WriteString(node.Tag)
	for _, attr := range node.Attrs {
		b.WriteString(" ")
		b.WriteString(attr.Name)
		if !attr.Bool {
			b.WriteString("=\"")
			b.WriteString(strings.ReplaceAll(attr.Value, "\"", "&quot;"))
			b.WriteString("\"")
		}
	}
	if len(node.Children) == 0 {
		b.WriteString("></")
		b.WriteString(node.Tag)
		b.WriteString(">\n")
		return b.String()
	}
	b.WriteString(">\n")
	for _, child := range node.Children {
		b.WriteString(renderWxmlExprNode(child, depth+1))
	}
	b.WriteString(indent)
	b.WriteString("</")
	b.WriteString(node.Tag)
	b.WriteString(">\n")
	return b.String()
}

func setWxmlAttr(node *wxmlExprNode, name, value string) {
	name = normalizeWxmlAttrName(node.Tag, name)
	for i := range node.Attrs {
		if node.Attrs[i].Name == name {
			node.Attrs[i].Value = value
			node.Attrs[i].Bool = false
			return
		}
	}
	node.Attrs = append(node.Attrs, wxmlExprAttr{Name: name, Value: value})
}

func setWxmlBoolAttr(node *wxmlExprNode, name string) {
	name = normalizeWxmlAttrName(node.Tag, name)
	for i := range node.Attrs {
		if node.Attrs[i].Name == name {
			if strings.HasPrefix(name, "wx:") {
				node.Attrs[i].Bool = true
			} else {
				node.Attrs[i].Value = "true"
				node.Attrs[i].Bool = false
			}
			return
		}
	}
	if strings.HasPrefix(name, "wx:") {
		node.Attrs = append(node.Attrs, wxmlExprAttr{Name: name, Bool: true})
	} else {
		node.Attrs = append(node.Attrs, wxmlExprAttr{Name: name, Value: "true"})
	}
}

func normalizeWxmlAttrName(tag, name string) string {
	if !isBuiltinWxmlTag(tag) || strings.HasPrefix(name, "bind") || strings.HasPrefix(name, "catch") || strings.HasPrefix(name, "mut-bind") || strings.HasPrefix(name, "capture-") || strings.HasPrefix(name, "wx:") || strings.HasPrefix(name, "data-") {
		return name
	}
	var b strings.Builder
	for i, r := range name {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r + ('a' - 'A'))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isBuiltinWxmlTag(tag string) bool {
	switch tag {
	case "view", "scroll-view", "swiper", "swiper-item", "image", "icon", "text", "button", "input", "textarea", "picker", "picker-view", "picker-view-column", "movable-area", "movable-view", "video", "camera", "canvas", "map", "web-view", "cover-view", "cover-image", "rich-text", "progress", "checkbox", "checkbox-group", "radio", "radio-group", "switch", "slider", "form", "label", "navigator", "audio", "live-player", "live-pusher", "ad", "ad-custom", "page-container", "share-element", "root-portal", "match-media", "page-meta", "navigation-bar", "keyboard-accessory", "editor", "functional-page-navigator", "open-data", "official-account", "voip-room":
		return true
	default:
		return false
	}
}

func firstAssignedObject(statement ast.Statement) string {
	block, ok := statement.(*ast.BlockStatement)
	if !ok {
		return ""
	}
	for _, child := range block.List {
		exprStmt, ok := child.(*ast.ExpressionStatement)
		if !ok {
			continue
		}
		assign, ok := exprStmt.Expression.(*ast.AssignExpression)
		if !ok {
			continue
		}
		dot, ok := assign.Left.(*ast.DotExpression)
		if !ok {
			continue
		}
		if string(dot.Identifier.Name) != "wxVkey" && string(dot.Identifier.Name) != "wxXCkey" {
			continue
		}
		if name := identName(dot.Left); name != "" {
			return name
		}
	}
	return ""
}

func cloneWxmlRoots(source map[string]*wxmlExprNode) map[string]*wxmlExprNode {
	cloned := make(map[string]*wxmlExprNode, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func bindingName(binding *ast.Binding) string {
	if binding == nil {
		return ""
	}
	return identName(binding.Target)
}

func identName(expression ast.Expression) string {
	identifier, ok := expression.(*ast.Identifier)
	if !ok {
		return ""
	}
	return string(identifier.Name)
}

func argIdent(call *ast.CallExpression, index int) string {
	if index < 0 || index >= len(call.ArgumentList) {
		return ""
	}
	return identName(call.ArgumentList[index])
}

func exprString(expression ast.Expression) (string, bool) {
	switch value := expression.(type) {
	case *ast.StringLiteral:
		return string(value.Value), true
	case *ast.NumberLiteral:
		n, ok := numberValue(value.Value)
		return strconv.Itoa(n), ok
	default:
		return "", false
	}
}

func callString(call *ast.CallExpression, index int) (string, bool) {
	if index < 0 || index >= len(call.ArgumentList) {
		return "", false
	}
	return exprString(call.ArgumentList[index])
}

func exprInt(expression ast.Expression) (int, bool) {
	switch value := expression.(type) {
	case *ast.NumberLiteral:
		return numberValue(value.Value)
	case *ast.UnaryExpression:
		if value.Operator.String() == "-" {
			n, ok := exprInt(value.Operand)
			return -n, ok
		}
	}
	return 0, false
}

func callInt(call *ast.CallExpression, index int) (int, bool) {
	if index < 0 || index >= len(call.ArgumentList) {
		return 0, false
	}
	return exprInt(call.ArgumentList[index])
}

func numberValue(value interface{}) (int, bool) {
	switch n := value.(type) {
	case int:
		return n, true
	case int8:
		return int(n), true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case uint:
		return int(n), true
	case uint8:
		return int(n), true
	case uint16:
		return int(n), true
	case uint32:
		return int(n), true
	case uint64:
		return int(n), true
	case float32:
		return int(n), true
	case float64:
		return int(n), true
	default:
		text := fmt.Sprint(value)
		number, err := strconv.Atoi(text)
		if err == nil {
			return number, true
		}
		return 0, false
	}
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
