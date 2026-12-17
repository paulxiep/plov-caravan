package ecmascript

// arguments reads the call's five arguments, from just after its opening
// parenthesis through the closing one, left to right. The first fault decides
// and nothing after it is read: a quotation mark starts a string, which must
// be followed by a comma (a parenthesis after the fifth); a comma, a
// parenthesis or the end of the file where an argument belongs is a call that
// is not five arguments; any other token is an argument that is not a string.
// It reports whether the arguments are right; otherwise c holds the fault. A
// comment that is not closed on the way is a failure of the head (r.bad).
func (r *reader) arguments(c *call) bool {
	failed := func(f fault, arg int) bool {
		c.fault, c.arg = f, arg
		return false
	}
	for i := 0; i < argumentCount; i++ {
		if !r.skip() {
			return false
		}
		if r.at == len(r.data) {
			return failed(faultShape, i)
		}
		switch r.data[r.at] {
		case '"', '\'':
		case ',', ')':
			return failed(faultShape, i)
		default:
			return failed(faultNotLiteral, i)
		}
		s, ok := r.str()
		if !ok {
			return false
		}
		if !s.valid {
			return failed(faultEscape, i)
		}
		c.values[i] = s.value
		if !r.skip() {
			return false
		}
		if r.at == len(r.data) {
			return failed(faultShape, i)
		}
		last := i == argumentCount-1
		switch next := r.data[r.at]; {
		case next == ',':
			r.at++
		case next == ')' && last:
			r.at++
			return true
		case next == ')':
			return failed(faultShape, i)
		default:
			return failed(faultNotLiteral, i)
		}
	}
	// A comma after the fifth argument, then the closing parenthesis.
	if !r.skip() {
		return false
	}
	if r.at == len(r.data) || r.data[r.at] != ')' {
		return failed(faultShape, argumentCount)
	}
	r.at++
	return true
}
