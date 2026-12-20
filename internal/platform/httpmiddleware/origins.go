package httpmiddleware

func AllowedOrigin(values, allowedOrigins []string) (string, bool) {
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	for _, allowedOrigin := range allowedOrigins {
		if values[0] == allowedOrigin {
			return values[0], true
		}
	}
	return "", false
}
