package httpapi

import "regexp"

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)

func validateUsername(username string) string {
	if !usernamePattern.MatchString(username) {
		return "用户名需为 3–32 位字母、数字、下划线或短横线"
	}
	return ""
}

func validatePassword(password string) string {
	if len(password) < 10 {
		return "密码至少 10 个字符"
	}
	if len(password) > 128 {
		return "密码不能超过 128 个字符"
	}
	return ""
}
