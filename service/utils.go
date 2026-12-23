package service

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var nonAlphaNumeric = regexp.MustCompile(`[^a-z0-9]+`)

func Standardize(text string) string {
	if text == "" {
		return "unknown"
	}

	result := strings.ToLower(text)

	// Replace any non-alphanumeric characters with a single hyphen
	result = nonAlphaNumeric.ReplaceAllString(result, "-")

	for strings.Contains(result, "--") {
		result = strings.Replace(result, "--", "-", -1)
	}

	// Remove any leading or trailing hyphens
	result = strings.Trim(result, "-")

	return result
}

// GenerateYAMLFromComposeApp renders a LOADED compose app (every value literal) as a compose file: `$` is written `$$`.
func GenerateYAMLFromComposeApp(compose ComposeApp) ([]byte, error) {
	return marshalCompose(compose, func(_ bool, value string) string {
		return strings.ReplaceAll(value, "$", "$$")
	})
}

var anyDollar = regexp.MustCompile(`\$\$|\$`)

// a reference to a variable CasaOS fills in ($AppID, $PUID...), else a single `$`
func storeVariableOrDollar() string {
	names := "AppID"
	for name := range baseInterpolationMap() {
		names += "|" + name
	}
	return `\$\{(?:` + names + `)\}|\$(?:` + names + `)\b|\$`
}

// GenerateYAMLFromInstall renders an install request, which was loaded WITH interpolation: every `$` left in a value is
// literal (`$$` in the request), except a reference to a CasaOS variable, which is filled in on each load of the file.
func GenerateYAMLFromInstall(compose ComposeApp) ([]byte, error) {
	variableOrDollar := regexp.MustCompile(storeVariableOrDollar())

	return marshalCompose(compose, func(_ bool, value string) string {
		return variableOrDollar.ReplaceAllStringFunc(value, escapeLoneDollar)
	})
}

func escapeLoneDollar(match string) string {
	if match == "$" {
		return "$$"
	}
	return match
}

// GenerateYAMLFromSettings renders the compose file sent by the Settings page (parsed without interpolation).
// `$$` is already escaped and stays; a lone `$` is literal. Outside `environment`, CasaOS variables ($AppID, $PUID...)
// keep interpolating. Applying it twice changes nothing, so values cannot grow from one save to the next.
func GenerateYAMLFromSettings(compose ComposeApp) ([]byte, error) {
	storeDollar := regexp.MustCompile(`\$\$|` + storeVariableOrDollar())

	return marshalCompose(compose, func(isEnv bool, value string) string {
		re := storeDollar
		if isEnv {
			re = anyDollar
		}
		return re.ReplaceAllStringFunc(value, escapeLoneDollar)
	})
}

// marshalCompose is yaml.Marshal with escape applied to every string value (compose interpolates them all).
func marshalCompose(compose ComposeApp, escape func(isEnv bool, value string) string) ([]byte, error) {
	var doc yaml.Node
	if err := doc.Encode(compose); err != nil {
		return nil, err
	}

	var walk func(node *yaml.Node, isEnv bool)
	walk = func(node *yaml.Node, isEnv bool) {
		switch node.Kind {
		case yaml.MappingNode:
			for i := 1; i < len(node.Content); i += 2 {
				walk(node.Content[i], isEnv || node.Content[i-1].Value == "environment")
			}
		case yaml.SequenceNode:
			for _, child := range node.Content {
				walk(child, isEnv)
			}
		case yaml.ScalarNode:
			if node.Tag != "!!str" {
				return
			}
			node.Value = escape(isEnv, node.Value)
			// yaml.v3 leaves some strings plain that the browser reads as numbers (big hex)
			if node.Style == 0 && node.Value != "" && strings.ContainsRune("0123456789+-.", rune(node.Value[0])) {
				node.Style = yaml.DoubleQuotedStyle
			}
		}
	}
	walk(&doc, false)

	return yaml.Marshal(&doc)
}
