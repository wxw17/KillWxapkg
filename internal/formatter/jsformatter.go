package formatter

import (
	"bytes"
	"io"
	"strings"

	"github.com/dop251/goja/parser"
	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"

	"github.com/ditashi/jsbeautifier-go/jsbeautifier"
)

// JSFormatter 结构体，用于格式化 JavaScript 代码
type JSFormatter struct{}

// NewJSFormatter 创建一个新的 JSFormatter 实例
func NewJSFormatter() *JSFormatter {
	return &JSFormatter{}
}

// Format 方法用于格式化 JavaScript 代码
// input: 原始的 JavaScript 代码字节切片
// 返回值: 格式化后的 JavaScript 代码字节切片和错误信息（如果有）
func (f *JSFormatter) Format(input []byte) ([]byte, error) {
	// 将输入数据转换为字符串，并去除前后空白
	code := string(bytes.TrimSpace(input))

	// 使用 jsbeautifier 库格式化 JavaScript 代码
	beautifiedCode, err := jsbeautifier.Beautify(&code, jsbeautifier.DefaultOptions())
	if err != nil {
		return input, err
	}

	// jsbeautifier-go may split the async modifier and function keyword onto
	// separate lines, which is invalid JavaScript and breaks preview builds.
	beautifiedCode = joinAsyncFunctionBreaks(beautifiedCode)
	// Preserve valid source if the legacy formatter cannot represent modern syntax.
	if _, originalErr := parser.ParseFile(nil, "", code, 0); originalErr == nil {
		if _, formattedErr := parser.ParseFile(nil, "", beautifiedCode, 0); formattedErr != nil {
			return []byte(code), nil
		}
	}

	return []byte(beautifiedCode), nil
}

func init() {
	RegisterFormatter(".js", NewJSFormatter())
}

// Token-aware joining must not rewrite string/template literals or comments.
func joinAsyncFunctionBreaks(code string) string {
	lexer := js.NewLexer(parse.NewInputString(code))
	var out strings.Builder
	offset := 0
	asyncEnd := -1
	whitespaceStart := -1
	for {
		typ, data := lexer.Next()
		if typ == js.ErrorToken {
			if lexer.Err() != io.EOF {
				out.WriteString(code[offset:])
			}
			return out.String()
		}
		text := string(data)
		if typ == js.WhitespaceToken || typ == js.LineTerminatorToken {
			if asyncEnd >= 0 {
				if whitespaceStart < 0 {
					whitespaceStart = out.Len()
				}
			}
		} else {
			if text == "function" && asyncEnd >= 0 && whitespaceStart >= 0 && strings.ContainsAny(code[asyncEnd:offset], "\r\n") {
				previous := out.String()
				out.Reset()
				out.WriteString(previous[:whitespaceStart])
				out.WriteByte(' ')
			}
			asyncEnd = -1
			whitespaceStart = -1
			if text == "async" && js.IsIdentifierName(typ) {
				asyncEnd = offset + len(data)
			}
		}
		out.Write(data)
		offset += len(data)
	}
}
