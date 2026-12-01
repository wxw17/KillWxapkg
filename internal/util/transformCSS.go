package util

import (
	"io"
	"strings"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/css"
)

// TransformCSS restores platform tag selectors but preserves all declarations,
// especially vendor-only layout properties needed by WebView/WXSS. Grammar-level
// parsing also keeps nested @media/@supports blocks and keyframes intact.
func TransformCSS(style string) string {
	p := css.NewParser(parse.NewInputString(style), false)
	var out strings.Builder
	for {
		grammar, _, data := p.Next()
		if grammar == css.ErrorGrammar {
			if p.Err() != io.EOF {
				return style
			} // Never discard source on unsupported syntax.
			return out.String()
		}
		switch grammar {
		case css.AtRuleGrammar, css.BeginAtRuleGrammar, css.BeginRulesetGrammar, css.QualifiedRuleGrammar, css.DeclarationGrammar, css.CustomPropertyGrammar:
			out.Write(data)
			if grammar == css.DeclarationGrammar || grammar == css.CustomPropertyGrammar {
				out.WriteByte(':')
			}
			values := p.Values()
			for i, token := range values {
				value := string(token.Data)
				if grammar == css.BeginRulesetGrammar || grammar == css.QualifiedRuleGrammar {
					isType := token.TokenType == css.IdentToken
					if i > 0 {
						prev := values[i-1]
						if prev.TokenType == css.ColonToken || prev.TokenType == css.DelimToken && string(prev.Data) == "." {
							isType = false
						}
					}
					if isType {
						if strings.HasPrefix(value, "wx-") {
							value = strings.TrimPrefix(value, "wx-")
						} else if value == "body" {
							value = "page"
						}
					}
				}
				out.WriteString(value)
			}
			if grammar == css.BeginAtRuleGrammar || grammar == css.BeginRulesetGrammar {
				out.WriteString("{\n")
			} else if grammar != css.QualifiedRuleGrammar {
				out.WriteString(";\n")
			}
		default:
			out.Write(data)
			out.WriteByte('\n')
		}
	}
}
