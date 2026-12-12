package service

import (
	"encoding/json"
	"math"
	"strings"

	"github.com/go-playground/validator/v10"

	"github.com/soulgarden/twelvedata-hackathon/app/engine/internal/jsonnumber"
)

const (
	symbolTag          = "marketSymbol"
	textTag            = "jsonText"
	boolTag            = "jsonBool"
	uniqueTag          = "unique"
	choiceSeparator    = ", "
	keySymbols         = "symbols"
	reasonSymbols      = "symbols: supply at least one symbol"
	reasonDuplicate    = "symbols[%d]: duplicate of symbols[%d]"
	reasonSymbol       = "%s: supply a nonblank symbol without surrounding whitespace. Real symbols cannot contain commas. Injected symbols require the exact EVAL: prefix and a nonblank suffix"
	finiteTag          = "finiteNumber"
	wholeTag           = "wholeNumber"
	atMostOneTag       = "atMostOne"
	integerTag         = finiteTag + "," + wholeTag
	symbolListTags     = "min=1," + uniqueTag + ",dive," + symbolTag
	injectedSymbolTags = "startswith=" + evalPrefix + "," + symbolTag
	positiveTag        = "gt=0"
	oneDigit           = "1"
)

// Register the domain checks once. Only static tags are cached. Never build
// a validation tag from a user-supplied key, value or output selector.
var validate = newValidator()

func newValidator() *validator.Validate {
	v := validator.New(validator.WithRequiredStructEnabled())
	for tag, check := range map[string]validator.Func{
		textTag: func(f validator.FieldLevel) bool { _, ok := f.Field().Interface().(string); return ok },
		boolTag: func(f validator.FieldLevel) bool { _, ok := f.Field().Interface().(bool); return ok },
		symbolTag: func(f validator.FieldLevel) bool {
			symbol := f.Field().String()
			if suffix, ok := strings.CutPrefix(symbol, evalPrefix); ok {
				return suffix != "" && strings.TrimSpace(symbol) == symbol
			}
			return isRealSymbol(symbol)
		},
		finiteTag: func(f validator.FieldLevel) bool {
			n, ok := f.Field().Interface().(float64)
			return ok && !math.IsNaN(n) && !math.IsInf(n, 0)
		},
		wholeTag: func(f validator.FieldLevel) bool {
			digits, point, ok := jsonnumber.DecimalDigits(f.Parent().String())
			return ok && (digits == "" || len(digits) <= point)
		},
		atMostOneTag: func(f validator.FieldLevel) bool {
			digits, point, ok := jsonnumber.DecimalDigits(f.Parent().String())
			return ok && (digits == "" || point < 1 || point == 1 && digits == oneDigit)
		},
	} {
		if err := v.RegisterValidation(tag, check); err != nil {
			panic(err) // invalid static validator configuration
		}
	}
	return v
}

func finiteValue(raw any) (float64, bool) {
	n, ok := raw.(json.Number)
	if !ok {
		return 0, false
	}
	return jsonnumber.Float64(n.String())
}

func validateSymbols(symbols []string) error {
	err := validate.VarWithKey(keySymbols, symbols, symbolListTags)
	if err == nil {
		return nil
	}
	if failures, ok := err.(validator.ValidationErrors); ok {
		switch first := failures[0]; first.Tag() {
		case symbolTag:
			return invalid(reasonSymbol, first.Namespace())
		case uniqueTag:
			seen := make(map[string]int, len(symbols))
			for i, symbol := range symbols {
				if previous, found := seen[symbol]; found {
					return invalid(reasonDuplicate, i, previous)
				}
				seen[symbol] = i
			}
		}
	}
	return invalid(reasonSymbols)
}
