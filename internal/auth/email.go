package auth

import (
	"errors"
	"net/mail"
	"strings"
)

// ValidateEmail 校验邮箱格式；空字符串视为合法（邮箱可选），由调用方按场景决定是否必填。
func ValidateEmail(email string) error {
	if email == "" {
		return nil
	}
	if strings.TrimSpace(email) != email {
		return errors.New("邮箱不能包含首尾空白")
	}
	if len(email) > 254 {
		return errors.New("邮箱长度超过 254")
	}
	if strings.ContainsAny(email, " \t\r\n") {
		return errors.New("邮箱不能包含空白字符")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || addr.Name != "" {
		return errors.New("邮箱格式非法")
	}
	at := strings.LastIndex(email, "@")
	if at <= 0 || !strings.Contains(email[at+1:], ".") {
		return errors.New("邮箱域名需包含点")
	}
	return nil
}
