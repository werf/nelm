package util

// Unwrap returns the error of the underlying validation package, a *jsonschema.ValidationError.
func (e JSONSchemaValidationError) Unwrap() error {
	return e.embeddedErr
}
