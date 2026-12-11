package qr

// Арифметика GF(2^8) по модулю x^8+x^4+x^3+x^2+1 (0x11D) и коды Рида — Соломона QR.
// Здесь — сторона кодировщика; исправление ошибок декодера — в rsdecode.go.

func gfMul(x, y byte) byte {
	var z int
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>uint(i))&1) * int(x)
	}
	return byte(z)
}

// rsDivisor — порождающий многочлен степени degree, старший коэффициент (всегда 1) опущен.
func rsDivisor(degree int) []byte {
	res := make([]byte, degree)
	res[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := range res {
			res[j] = gfMul(res[j], root)
			if j+1 < len(res) {
				res[j] ^= res[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return res
}

// rsRemainder — байты коррекции для data.
func rsRemainder(data, divisor []byte) []byte {
	res := make([]byte, len(divisor))
	for _, b := range data {
		f := b ^ res[0]
		copy(res, res[1:])
		res[len(res)-1] = 0
		for i, c := range divisor {
			res[i] ^= gfMul(c, f)
		}
	}
	return res
}
