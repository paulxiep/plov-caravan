package load

import (
	"errors"
	"math/big"
	"strconv"
	"strings"
)

// maxDigits is the length of a number's text. What judges a number later works
// with all its digits, which for a very long one is slow.
const maxDigits = 1000

// refusal says why a scalar is refused, with the edit that mends it and the rule it
// breaks, see told. None of the three repeats what is written: a refused text is read
// no further, so nothing later could keep a password out of what is said of it. The
// zero value refuses nothing.
type refusal struct{ message, hint, rule string }

const (
	quoteNumber = "put it in quotes if it is text"
	numberRule  = "a number has at most 1,000 digits and is one a 64-bit float can hold, and text that looks like a number is in quotes"
)

// refuseNumber judges a number in JSON's form. A float64 must be able to hold
// it, but need not hold it exactly: an exponent beyond that range stands for a
// number that would take very long to write out.
func refuseNumber(s string) refusal {
	if len(s) > maxDigits {
		return refusal{"the number here has more than 1,000 digits", quoteNumber, numberRule}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return refusal{"the number here is too large", quoteNumber, numberRule}
	}
	if mantissa, _, _ := strings.Cut(strings.ToLower(s), "e"); f == 0 && strings.ContainsAny(mantissa, "123456789") {
		return refusal{"the number here is too close to zero", quoteNumber, numberRule}
	}
	return refusal{}
}

// integer returns a YAML integer in JSON's form. It reads the forms a compose
// file may hold too: a plus sign, underscores between digits, and hexadecimal,
// octal (0o17) and binary numbers.
func integer(s string) (string, refusal) {
	digits := strings.ReplaceAll(s, "_", "")
	sign, digits := cutSign(digits)
	if startsWithZero(digits) {
		return "", leadingZero()
	}
	if digits != "" && strings.Trim(digits, "0123456789") == "" {
		return sign + digits, refusal{}
	}
	n, ok := new(big.Int).SetString(digits, 0)
	if !ok {
		return "", refusal{"the number here cannot be read", quoteNumber, numberRule}
	}
	return sign + n.String(), refusal{}
}

// float returns a YAML float in JSON's form, with its digits as they are. JSON
// wants a digit on each side of the point and no zero before another digit.
func float(s string) (string, refusal) {
	sign, digits := cutSign(strings.ReplaceAll(s, "_", ""))
	if strings.Trim(digits, "0123456789") == "" { // an integer too large for the library's integers
		return integer(s)
	}
	if strings.ContainsAny(strings.ToLower(digits), "in") {
		return "", refusal{"the number here is not finite", quoteNumber, numberRule}
	}
	end := strings.IndexAny(digits, "eE")
	if end < 0 {
		end = len(digits)
	}
	whole, fraction, point := strings.Cut(digits[:end], ".")
	if whole = strings.TrimLeft(whole, "0"); whole == "" {
		whole = "0"
	}
	if point {
		if fraction == "" {
			fraction = "0"
		}
		whole += "." + fraction
	}
	return sign + whole + digits[end:], refusal{}
}

func cutSign(s string) (sign, digits string) {
	if digits, ok := strings.CutPrefix(s, "-"); ok {
		return "-", digits
	}
	return "", strings.TrimPrefix(s, "+")
}

func startsWithZero(digits string) bool {
	return len(digits) > 1 && digits[0] == '0' && digits[1] >= '0' && digits[1] <= '9'
}

// leadingZero refuses an integer such as 010, which is 8 to one reader of YAML and
// 10 to another. The author may have meant either, or text, so the hint is the rule.
// A sign and underscores are no digits, so -010 and 0_7 are such integers too. 0o17
// is not decimal, and 08.5 and 01e2 are no integers: each has one meaning, and is read.
func leadingZero() refusal {
	const rule = "a decimal integer of more than one digit does not have a zero as its first digit, and text that looks like a number is in quotes"
	return refusal{"the integer here has a zero as its first digit", rule, rule}
}

// tooLarge says whether a text without quotes has the form of a number and is
// one that no float64 can hold.
func tooLarge(s string) bool {
	plain := strings.ReplaceAll(s, "_", "")
	if plain == "" || !strings.ContainsAny(plain[len(plain)-1:], ".0123456789") || strings.Trim(plain, "+-.eE0123456789") != "" {
		return false
	}
	_, err := strconv.ParseFloat(plain, 64)
	return errors.Is(err, strconv.ErrRange)
}

// whole returns a number in JSON's form as an integer without a fraction or an
// exponent when it is one, and unchanged when it is not. It works on the digits,
// so none is lost. The number is one that refuseNumber lets pass.
func whole(s string) string {
	sign, digits := cutSign(s)
	mantissa, power, _ := strings.Cut(strings.ToLower(digits), "e")
	before, after, _ := strings.Cut(mantissa, ".")
	digits = strings.TrimLeft(before+after, "0")
	if digits == "" {
		return "0"
	}
	exponent := 0
	if power != "" {
		n, err := strconv.Atoi(power)
		if err != nil {
			return s
		}
		exponent = n
	}
	exponent -= len(after)
	significant := strings.TrimRight(digits, "0")
	exponent += len(digits) - len(significant)
	if exponent < 0 {
		return s
	}
	return sign + significant + strings.Repeat("0", exponent)
}
