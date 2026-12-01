package unpack

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"github.com/Ackites/KillWxapkg/internal/config"
	"github.com/dop251/goja"
)

type XmlParser struct {
	OutputDir string
	// 解析器版本
	Version string
}

// 获取生成函数
func getFuc(code string, gwx map[string]interface{}) {
	re := regexp.MustCompile(`else\s+__wxAppCode__\['([^']+\.wxml)'\]\s*=\s*(\$[^;]+;)`)

	matches := re.FindAllStringSubmatch(code, -1)
	if len(matches) > 0 {
		for _, match := range matches {
			gwx[match[1]] = match[2]
		}
	}
}

// 提取函数名和参数
func extractFuncNameAndArgs(gencode string) (string, []interface{}) {
	re := regexp.MustCompile(`(\$\w+)\s*\(\s*'(.*?)'\s*\)`)
	matches := re.FindStringSubmatch(gencode)
	if len(matches) < 3 {
		return "", nil
	}

	funcName := matches[1]
	arg := matches[2]

	return funcName, []interface{}{arg}
}

// 递归调用函数直到获得非函数结果
func getFinalResult(vm *goja.Runtime, value goja.Value, firstArgs ...goja.Value) (goja.Value, error) {
	firstCall := true
	for value != nil && value.ExportType() != nil && value.ExportType().Kind() == reflect.Func {
		fn, ok := goja.AssertFunction(value)
		if !ok {
			return nil, fmt.Errorf("expected function, got %T", value.Export())
		}

		args := []goja.Value(nil)
		if firstCall && len(firstArgs) > 0 {
			args = firstArgs
		}
		var err error
		value, err = fn(goja.Undefined(), args...)
		if err != nil {
			return nil, err
		}
		firstCall = false
	}
	return value, nil
}

// 生成视图代码
func getDomTree(node interface{}) string {
	// 用于构建 XML 字符串的函数
	var processNodes func(node map[string]interface{}, indentLevel int, isRoot bool) string
	processNodes = func(node map[string]interface{}, indentLevel int, isRoot bool) string {
		var sb strings.Builder

		// 生成缩进
		indent := strings.Repeat("\t", indentLevel)

		// 获取标签名称
		tag, ok := node["tag"].(string)
		if !ok {
			return ""
		}
		tag = strings.TrimPrefix(tag, "wx-") // 去除前缀 wx-

		// 如果是根节点，不添加开始标签
		if !isRoot {
			// 开始标签
			sb.WriteString(indent)
			sb.WriteString("<")
			sb.WriteString(tag)

			// 处理属性
			if attr, ok := node["attr"].(map[string]interface{}); ok {
				for key, value := range attr {
					key = strings.TrimPrefix(key, "$wxs:")
					if strings.HasPrefix(key, "$") {
						continue
					}
					if value == nil {
						sb.WriteString(fmt.Sprintf(" %s=\"\"", key))
					} else {
						sb.WriteString(fmt.Sprintf(" %s=\"%v\"", key, value))
					}
				}
			}

			// 结束标签
			sb.WriteString(">")
		}

		// 处理子节点
		if children, ok := node["children"].([]interface{}); ok {
			if len(children) > 0 && !isRoot {
				sb.WriteString("\n")
			}
			for _, child := range children {
				if childMap, ok := child.(map[string]interface{}); ok {
					sb.WriteString(processNodes(childMap, indentLevel+1, false))
				} else {
					// 如果 children 是字符串且字符串为空，则不换行
					if str, ok := child.(string); ok {
						if str != "" {
							sb.WriteString(strings.Repeat("\t", indentLevel+1))
							sb.WriteString(str + "\n")
						}
					}
				}
			}
		}

		// 结束标签（如果不是根节点）
		if !isRoot {
			sb.WriteString(indent)
			sb.WriteString("</")
			sb.WriteString(tag)
			sb.WriteString(">\n")
		}

		return sb.String()
	}

	// 将根节点转换为 map
	rootNode, ok := node.(map[string]interface{})
	if !ok {
		return ""
	}

	// 生成并返回最终的 XML 字符串，不包括根标签
	return processNodes(rootNode, 0, true)
}

func newXmlRuntime(scriptCode string) (*goja.Runtime, error) {
	vm := goja.New()

	console := vm.NewObject()
	_ = console.Set("log", func(call goja.FunctionCall) goja.Value {
		for _, arg := range call.Arguments {
			fmt.Println(arg.String())
		}
		return goja.Undefined()
	})
	_ = console.Set("error", func(call goja.FunctionCall) goja.Value {
		for _, arg := range call.Arguments {
			fmt.Println("ERROR:", arg.String())
		}
		return goja.Undefined()
	})
	_ = console.Set("warn", func(call goja.FunctionCall) goja.Value {
		for _, arg := range call.Arguments {
			fmt.Println("WARN:", arg.String())
		}
		return goja.Undefined()
	})
	_ = vm.Set("console", console)

	safeScript := `
try {
` + scriptCode + `
} catch (e) {
	console.error(e);
}
`
	if _, err := vm.RunString(safeScript); err != nil {
		var gojaErr *goja.Exception
		if errors.As(err, &gojaErr) {
			return nil, fmt.Errorf("JavaScript error: %s", gojaErr.String())
		}
		return nil, fmt.Errorf("JavaScript error: %w", err)
	}
	return vm, nil
}

func getXml(path string, scriptCode, gencode string, results chan<- map[string]interface{}, wg *sync.WaitGroup, version string, sem chan struct{}) {
	defer wg.Done()

	// 限制并发数
	sem <- struct{}{}
	// 释放信号量
	defer func() { <-sem }()

	// 提取函数名和参数
	funcName, params := extractFuncNameAndArgs(gencode)
	if funcName == "" {
		log.Printf("Error extracting function name and arguments from gencode: %s\n", gencode)
		return
	}

	vm, err := newXmlRuntime(scriptCode)
	if err != nil {
		log.Printf("Error running script: %v\n", err)
		return
	}

	// 获取函数对象和模板函数源码。
	functionValue := vm.Get(funcName)
	funcSource := functionValue.String()
	fn, ok := goja.AssertFunction(functionValue)
	if !ok {
		log.Printf("Error asserting function for %s\n", funcName)
		return
	}

	// 准备参数列表
	args := make([]goja.Value, len(params))
	for i, param := range params {
		args[i] = vm.ToValue(param)
	}

	// 调用函数并获取结果
	result, err := fn(goja.Undefined(), args...)
	if err != nil {
		log.Printf("Error calling function: %v\n", err)
		return
	}

	// 递归调用函数直到获得非函数结果。这个步骤同时会初始化模板的 ops 缓存。
	finalResult, finalErr := getFinalResult(vm, result, vm.Get("__wxDeepData__"))

	// 优先还原带动态表达式、条件和循环的 WXML。
	dynamicWxml, dynamicErr := decompileDynamicWxml(path, funcSource, vm)
	if dynamicErr == nil {
		results <- map[string]interface{}{path: dynamicWxml}
		return
	}
	log.Printf("Dynamic WXML restore failed for %s: %v\n", path, dynamicErr)

	if finalErr != nil {
		log.Printf("Error getting final result: %v\n", finalErr)
		return
	}

	// 静态 DOM 作为兜底。
	results <- map[string]interface{}{path: "<!-- KillWxapkg: static fallback; dynamic bindings may be incomplete. -->\n" + getDomTree(finalResult.Export())}
}

func getPluginXml(path, scriptCode string, results chan<- map[string]interface{}, wg *sync.WaitGroup, sem chan struct{}) {
	defer wg.Done()

	sem <- struct{}{}
	defer func() { <-sem }()

	vm, err := newXmlRuntime(scriptCode)
	if err != nil {
		log.Printf("Error running plugin template script: %v\n", err)
		return
	}

	appCode := vm.Get("__wxAppCode__")
	if appCode == nil || goja.IsUndefined(appCode) || goja.IsNull(appCode) {
		log.Printf("Plugin template registry is unavailable for %s\n", path)
		return
	}

	entry := appCode.ToObject(vm).Get(path)
	if entry == nil || goja.IsUndefined(entry) || goja.IsNull(entry) {
		log.Printf("Plugin template not found: %s\n", path)
		return
	}

	// Plugin templates registered by batchAddCompiledTemplate are stored as
	// [function]. The first call returns the actual renderer function; the
	// normal getFinalResult loop then produces the DOM tree.
	entryObject := entry.ToObject(vm)
	entryFunction := entryObject.Get("0")
	fn, ok := goja.AssertFunction(entryFunction)
	if !ok {
		log.Printf("Plugin template entry is not callable: %s\n", path)
		return
	}

	result, err := fn(goja.Undefined())
	if err != nil {
		log.Printf("Error calling plugin template %s: %v\n", path, err)
		return
	}

	finalResult, err := getFinalResult(vm, result, vm.Get("__wxDeepData__"))
	if err != nil {
		log.Printf("Error getting plugin template result %s: %v\n", path, err)
		results <- map[string]interface{}{path: "<!-- KillWxapkg: static fallback; plugin template recovery failed. -->\n" + getDomTree(fallbackWxmlDom())}
		return
	}

	results <- map[string]interface{}{path: "<!-- KillWxapkg: static fallback; dynamic bindings may be incomplete. -->\n" + getDomTree(finalResult.Export())}
}

func fallbackWxmlDom() map[string]interface{} {
	return map[string]interface{}{
		"tag": "wx-page",
		"children": []interface{}{
			map[string]interface{}{
				"tag":      "wx-view",
				"attr":     map[string]interface{}{},
				"children": []interface{}{},
			},
		},
	}
}

func pluginWxmlPaths(sourceDir string) []string {
	var paths []string

	_ = filepath.Walk(sourceDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() || filepath.Ext(path) != ".html" {
			return err
		}

		relPath, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return err
		}
		relPath = filepath.ToSlash(relPath)
		if !strings.HasPrefix(relPath, "__plugin__/") {
			return nil
		}

		pluginPath := strings.TrimPrefix(relPath, "__plugin__/")
		pluginPath = strings.TrimSuffix(pluginPath, ".html")
		paths = append(paths, "plugin-private://"+pluginPath+".wxml")
		return nil
	})

	return paths
}

func outputWxmlPath(path string) string {
	if strings.HasPrefix(path, "plugin-private://") {
		return filepath.FromSlash("__plugin__/" + strings.TrimPrefix(path, "plugin-private://"))
	}
	return filepath.FromSlash(strings.TrimPrefix(path, "./"))
}

func (p *XmlParser) Parse(option config.WxapkgInfo) error {
	saveDir := p.OutputDir

	var frameFile = option.Option.ViewSource
	// 存放生成函数代码
	var gwx = make(map[string]interface{})
	results := make(chan map[string]interface{})
	var wg sync.WaitGroup

	// 最大并发数
	const maxConcurrent = 5
	sem := make(chan struct{}, maxConcurrent)

	code, err := os.ReadFile(frameFile)
	if err != nil {
		log.Printf("Error reading file: %v\n", err)
		return err
	}

	codeStr := string(code)
	scriptCode := codeStr

	// 防止报错
	patch := `var global=globalThis;var window=globalThis;var noCss=true;var navigator={};navigator.userAgent="iPhone";window.screen={width:375,height:667};window.devicePixelRatio=2;
document={getElementsByTagName:()=>{}};function define(){};function require(){};
var setCssToHead=function(file,_xcInvalid,info){return ()=>{}};
var __wxDeepData__=(function(){var deep;var target={};var fallback=function(key){if(key==="length")return 0;if(key==="toString")return function(){return ""};if(key==="valueOf")return function(){return 0};if(typeof Symbol!=="undefined"&&key===Symbol.toPrimitive)return function(){return ""};return deep};deep=new Proxy(target,{get:function(obj,key){return key in obj?obj[key]:fallback(key)},apply:function(){return deep}});return deep})();`

	// 如果是 html 文件，提取 script 代码
	if strings.HasSuffix(frameFile, ".html") {
		scriptCode = matchScripts(codeStr)
	}

	scriptCode = strings.Replace(scriptCode, "var setCssToHead =", "var setCssToHead2 =", -1)
	scriptCode = strings.Replace(scriptCode, "var noCss", "var noCss2", -1)
	// 如果是子包
	if isSubpackage(&option) {
		scriptCode = strings.Replace(scriptCode, "$gwx('init', global);", "", 1)
	}

	// 正则匹配生成函数
	getFuc(scriptCode, gwx)

	scriptCode = patch + scriptCode

	// 运行主包和普通组件的生成函数
	for path, gencode := range gwx {
		wg.Add(1)
		go getXml(path, scriptCode, gencode.(string), results, &wg, p.Version, sem)
	}

	// 新版插件模板通过 batchAddCompiledTemplate 注册在 __wxAppCode__ 中，
	// 原始包里对应的 html 文件可以用来枚举所有插件 WXML 路径。
	for _, path := range pluginWxmlPaths(option.SourcePath) {
		wg.Add(1)
		go getPluginXml(path, scriptCode, results, &wg, sem)
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	finalResults := make(map[string]string)
	for result := range results {
		for k, v := range result {
			if content, ok := v.(string); ok {
				finalResults[k] = content
			} else {
				finalResults[k] = getDomTree(v)
			}
		}
	}

	for name, content := range finalResults {
		name = filepath.Join(saveDir, outputWxmlPath(name))
		err = save(name, []byte(content))
		if err != nil {
			log.Printf("Error saving file: %v\n", err)
		}
		log.Printf("Saved file: %s\n", name)
	}

	return nil
}
