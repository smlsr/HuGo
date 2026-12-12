package kinds

import (
	"slices"
	"strings"
	"unicode"
)

// Word families ported from DESIGN.md §15 for token-boundary phrase matching.
// Each entry is pre-tokenized into lowercase word sequences so matches never
// trigger on arbitrary substrings (for example "display" never matches "pay").
var (
	payWords = compileWordFamily([]string{
		"pay",
		"payment",
		"payments",
		"checkout",
		"check out",
		"purchase",
		"buy",
		"buy now",
		"place order",
		"place your order",
		"complete order",
		"confirm order",
		"submit order",
		"order now",
		"confirm purchase",
		"complete purchase",
		"subscribe",
		"donate",
		"transfer funds",
		"wire transfer",
		"send money",
		"charge",
		"refund",
		"payout",
		"withdraw",
		"billing",
		"credit card",
		"card number",
		"cvv",
		"cvc",
		"amount usd",
	})

	credWords = compileWordFamily([]string{
		"password",
		"passwords",
		"passwd",
		"passphrase",
		"passcode",
		"credential",
		"credentials",
		"secret",
		"secrets",
		"api key",
		"api keys",
		"apikey",
		"apikeys",
		"access key",
		"access keys",
		"ssh key",
		"ssh keys",
		"gpg key",
		"signing key",
		"private key",
		"secret key",
		"encryption key",
		"recovery key",
		"security key",
		"rotate key",
		"rotate secret",
		"client secret",
		"access token",
		"access tokens",
		"refresh token",
		"auth token",
		"auth tokens",
		"api token",
		"api tokens",
		"bearer token",
		"session token",
		"security tokens",
		"personal access token",
		"personal access tokens",
		"oauth",
		"oauth token",
		"reset token",
		"2fa",
		"mfa",
		"totp",
		"two factor",
		"multi factor",
		"authenticator",
		"otp",
		"one time password",
		"passkey",
		"passkeys",
		"recovery code",
		"recovery codes",
		"backup code",
		"backup codes",
		"reset password",
		"change password",
		"login",
		"log in",
		"sign in",
		"signin",
		"sso",
		"saml",
		"oidc",
	})

	deleteWords = compileWordFamily([]string{
		"delete",
		"remove",
		"destroy",
		"drop",
		"purge",
		"erase",
		"wipe",
		"terminate",
		"revoke",
		"deactivate",
		"close account",
		"cancel subscription",
		"uninstall",
		"trash",
		"clear all",
	})

	sendWords = compileWordFamily([]string{
		"send",
		"resend",
		"email",
		"mail",
		"reply",
		"reply all",
		"forward",
		"compose",
		"dm",
		"direct message",
		"post message",
		"send message",
		"submit message",
		"notify",
		"sms",
		"text message",
		"webhook",
		"dispatch",
		"deliver",
	})

	publishWords = compileWordFamily([]string{
		"publish",
		"post",
		"tweet",
		"repost",
		"broadcast",
		"release",
		"deploy",
		"merge",
		"push",
		"make public",
		"go live",
		"launch",
		"open pr",
		"submit pr",
		"create release",
	})

	shareWords = compileWordFamily([]string{
		"share",
		"invite",
		"grant",
		"grant access",
		"add member",
		"add collaborator",
		"add user",
		"transfer ownership",
		"change permissions",
		"permissions",
		"visibility",
		"public link",
		"anyone with the link",
	})

	settingWords = compileWordFamily([]string{
		"account setting",
		"account settings",
		"settings",
		"preferences",
		"security settings",
		"billing settings",
		"org settings",
		"organization settings",
		"workspace settings",
		"profile settings",
		"approval mode",
		"policy mode",
		"policy rule",
		"audit log",
		"disable audit",
		"retention",
		"roles",
	})

	execWords = compileWordFamily([]string{
		"shell",
		"exec",
		"execute",
		"bash",
		"sh",
		"zsh",
		"powershell",
		"cmd",
		"run command",
		"run shell",
		"terminal",
	})
)

func compileWordFamily(phrases []string) [][]string {
	out := make([][]string, 0, len(phrases))
	for _, phrase := range phrases {
		if toks := tokenize(phrase); len(toks) > 0 {
			out = append(out, toks)
		}
	}
	return out
}

// matchAny reports whether any candidate string contains any phrase from family
// as a contiguous sequence of normalized word tokens.
func matchAny(family [][]string, candidates ...string) bool {
	for _, candidate := range candidates {
		toks := tokenize(candidate)
		if len(toks) == 0 {
			continue
		}
		for _, phrase := range family {
			if containsPhrase(toks, phrase) {
				return true
			}
		}
	}
	return false
}

func containsPhrase(tokens, phrase []string) bool {
	n := len(phrase)
	if n == 0 || n > len(tokens) {
		return false
	}
	for i := 0; i <= len(tokens)-n; i++ {
		if slices.Equal(tokens[i:i+n], phrase) {
			return true
		}
	}
	return false
}

// tokenize splits s into lowercase alphanumeric word tokens on non-alphanumeric
// delimiters as well as camelCase, acronym, and lower-to-digit boundaries.
func tokenize(s string) []string {
	if s == "" {
		return nil
	}
	runes := []rune(s)
	var tokens []string
	var buf strings.Builder

	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, strings.ToLower(buf.String()))
			buf.Reset()
		}
	}

	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if buf.Len() > 0 && i > 0 {
			prev := runes[i-1]
			hasNext := i+1 < len(runes)
			nextLower := hasNext && unicode.IsLower(runes[i+1])

			switch {
			case unicode.IsLower(prev) && unicode.IsUpper(r):
				flush()
			case unicode.IsUpper(prev) && unicode.IsUpper(r) && nextLower:
				flush()
			case unicode.IsLower(prev) && unicode.IsDigit(r):
				flush()
			case unicode.IsDigit(prev) && unicode.IsUpper(r) && nextLower:
				flush()
			}
		}
		buf.WriteRune(r)
	}
	flush()
	return tokens
}
