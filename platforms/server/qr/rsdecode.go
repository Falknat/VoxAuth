package qr

import "errors"

// Исправление ошибок Рида — Соломона для декодера: синдромы, Берлекэмп — Мэсси, поиск Ченя и
// формула Форни. Корни порождающего многочлена — α^0…α^(n-1) (как в rsDivisor).

var (
	gfExp [512]byte
	gfLog [256]int
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = i
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < len(gfExp); i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfDiv(a, b byte) byte {
	if a == 0 {
		return 0
	}
	return gfExp[(gfLog[a]+255-gfLog[b])%255]
}

// alpha — α^e для любого целого e.
func alpha(e int) byte { return gfExp[((e%255)+255)%255] }

// polyEval — значение многочлена (коэффициенты от младшего к старшему) в точке x.
func polyEval(p []byte, x byte) byte {
	var y byte
	for i := len(p) - 1; i >= 0; i-- {
		y = gfMul(y, x) ^ p[i]
	}
	return y
}

var errRS = errors.New("qr: слишком много ошибок в блоке")

// rsCorrect исправляет блок на месте: данные и nsym байт коррекции, старшая степень — block[0].
func rsCorrect(block []byte, nsym int) error {
	n := len(block)
	synd := make([]byte, nsym)
	clean := true
	for j := range synd {
		var s byte
		a := alpha(j)
		for _, b := range block {
			s = gfMul(s, a) ^ b
		}
		synd[j] = s
		if s != 0 {
			clean = false
		}
	}
	if clean {
		return nil
	}

	// Берлекэмп — Мэсси: многочлен локаторов Λ (от младшего коэффициента)
	lambda := make([]byte, nsym+1)
	prev := make([]byte, nsym+1)
	lambda[0], prev[0] = 1, 1
	l, m, b := 0, 1, byte(1)
	for k := 0; k < nsym; k++ {
		d := synd[k]
		for i := 1; i <= l; i++ {
			d ^= gfMul(lambda[i], synd[k-i])
		}
		if d == 0 {
			m++
			continue
		}
		coef := gfDiv(d, b)
		t := append([]byte(nil), lambda...)
		for i := 0; i+m < len(lambda); i++ {
			lambda[i+m] ^= gfMul(coef, prev[i])
		}
		if 2*l <= k {
			l, prev, b, m = k+1-l, t, d, 1
		} else {
			m++
		}
	}
	if 2*l > nsym {
		return errRS
	}
	lambda = lambda[:l+1]

	// Чень: позиция i (степень n-1-i) ошибочна, если Λ(α^-(n-1-i)) = 0
	var pos []int
	for i := 0; i < n; i++ {
		if polyEval(lambda, alpha(-(n-1-i))) == 0 {
			pos = append(pos, i)
		}
	}
	if len(pos) != l {
		return errRS
	}

	// Форни: Ω = S·Λ mod x^nsym; e = X·Ω(X⁻¹) / Λ'(X⁻¹)
	omega := make([]byte, nsym)
	for i := range omega {
		for j := 0; j <= i && j < len(lambda); j++ {
			omega[i] ^= gfMul(synd[i-j], lambda[j])
		}
	}
	for _, i := range pos {
		p := n - 1 - i
		xinv := alpha(-p)
		var der byte
		for k := 1; k < len(lambda); k += 2 {
			der ^= gfMul(lambda[k], alpha(-p*(k-1)))
		}
		if der == 0 {
			return errRS
		}
		block[i] ^= gfMul(alpha(p), gfDiv(polyEval(omega, xinv), der))
	}

	for j := 0; j < nsym; j++ {
		var s byte
		a := alpha(j)
		for _, v := range block {
			s = gfMul(s, a) ^ v
		}
		if s != 0 {
			return errRS
		}
	}
	return nil
}
