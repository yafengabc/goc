package machine

// Bitset is a small growable bitset used by liveness and interference.
type Bitset []uint64

// NewBitset returns a bitset holding at least n bits.
func NewBitset(n int) Bitset {
	if n < 1 {
		n = 1
	}
	return make(Bitset, (n+63)/64)
}

func (b Bitset) ensure(i int) Bitset {
	if i < 0 {
		return b
	}
	w := i>>6 + 1
	if len(b) < w {
		nb := make(Bitset, w)
		copy(nb, b)
		return nb
	}
	return b
}

func (b Bitset) Set(i int) Bitset {
	b = b.ensure(i)
	b[i>>6] |= uint64(1) << uint(i&63)
	return b
}

func (b Bitset) Clear(i int) Bitset {
	if i >= 0 && i>>6 < len(b) {
		b[i>>6] &^= uint64(1) << uint(i&63)
	}
	return b
}

func (b Bitset) Has(i int) bool {
	if i < 0 || i>>6 >= len(b) {
		return false
	}
	return b[i>>6]&(uint64(1)<<uint(i&63)) != 0
}

func (b Bitset) OrWith(other Bitset) Bitset {
	if len(b) < len(other) {
		nb := make(Bitset, len(other))
		copy(nb, b)
		b = nb
	}
	for i, w := range other {
		b[i] |= w
	}
	return b
}

func (b Bitset) AndNotWith(other Bitset) Bitset {
	for i := range b {
		if i < len(other) {
			b[i] &^= other[i]
		}
	}
	return b
}

func (b Bitset) Clone() Bitset {
	nb := make(Bitset, len(b))
	copy(nb, b)
	return nb
}

func (b Bitset) Equal(other Bitset) bool {
	n := len(b)
	if len(other) > n {
		n = len(other)
	}
	for i := 0; i < n; i++ {
		var x, y uint64
		if i < len(b) {
			x = b[i]
		}
		if i < len(other) {
			y = other[i]
		}
		if x != y {
			return false
		}
	}
	return true
}

// ForEach calls f for every set bit in ascending order.
func (b Bitset) ForEach(f func(i int)) {
	for wi, w := range b {
		for w != 0 {
			bit := w & -w
			i := wi*64 + trailingZeros64(bit)
			f(i)
			w &^= bit
		}
	}
}

func trailingZeros64(x uint64) int {
	n := 0
	for x&1 == 0 {
		x >>= 1
		n++
	}
	return n
}

// Count returns the number of set bits.
func (b Bitset) Count() int {
	n := 0
	for _, w := range b {
		for w != 0 {
			w &= w - 1
			n++
		}
	}
	return n
}
