package wrapper

import (
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

// TokensForValue emits a literal value, quoting object keys named "for" so
// they cannot be mistaken for the start of a for-expression. Like hclwrite's
// TokensForValue, it panics if the value contains unknowns.
func TokensForValue(val cty.Value) hclwrite.Tokens {
	tokens := hclwrite.TokensForValue(val)
	var result hclwrite.Tokens
	for _, token := range tokens {
		// TokensForValue emits "for" as an identifier only for object keys.
		if token.Type == hclsyntax.TokenIdent && string(token.Bytes) == "for" {
			quoted := hclwrite.TokensForValue(cty.StringVal("for"))
			quoted[0].SpacesBefore = token.SpacesBefore
			result = append(result, quoted...)
		} else {
			result = append(result, token)
		}
	}
	return result
}
