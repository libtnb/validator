// Package translations provides localized message templates for the
// validator's built-in rules, keyed by rule signature, for use with
// validator.WithTranslation. Each function returns a fresh map, so a caller
// may edit entries before passing it on; templates use the same {field},
// {0}, {1} and {N+} placeholders as the English defaults.
package translations
