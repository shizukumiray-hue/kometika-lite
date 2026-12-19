package config

// File ini menangani offset entity Telegram yang memakai satuan UTF-16
// (code unit), bukan byte.
//
// Kenapa penting: sebelumnya main.go memotong string dengan
// `text[entity.Offset : entity.Offset+entity.Length]`. Untuk pesan ASCII hasilnya
// benar, tetapi begitu ada emoji (😀 = 2 code unit UTF-16, 4 byte UTF-8) atau
// huruf non-BMP, offset bergeser dan potongan string jadi salah / panic
// (slice bounds out of range). Fungsi TextRange di bawah mengonversi offset
// UTF-16 ke indeks byte dengan benar.

// TextRange mengambil potongan teks berdasarkan offset+length dalam satuan
// UTF-16, seperti yang dipakai entity Telegram.
//
// Return ok=false jika offset/length tidak masuk akal atau melewati panjang
// teks, sehingga pemanggil bisa skip entity tersebut tanpa panic.
func TextRange(text string, offset, length int) (string, bool) {
	if offset < 0 || length <= 0 {
		return "", false
	}

	startByte := -1
	endByte := -1

	// pos16 = posisi UTF-16 dari rune yang sedang diproses.
	pos16 := 0
	for byteIdx, r := range text {
		if pos16 == offset && startByte < 0 {
			startByte = byteIdx
		}
		if pos16 == offset+length {
			endByte = byteIdx
			break
		}
		if r > 0xFFFF {
			pos16 += 2 // rune di luar BMP memakai surrogate pair
		} else {
			pos16++
		}
	}

	if startByte < 0 {
		return "", false
	}
	if endByte < 0 {
		// Slice berakhir tepat di ujung teks.
		if pos16 != offset+length {
			return "", false
		}
		endByte = len(text)
	}
	return text[startByte:endByte], true
}

// UTF16Len mengembalikan panjang s dalam code unit UTF-16, satuan yang
// dipakai Telegram untuk offset/length entity dan batas caption media.
// Rune di luar BMP (emoji) dihitung 2 code unit.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// TruncateUTF16 memotong s agar panjangnya maksimal maxUnits code unit
// UTF-16, tanpa memotong surrogate pair (emoji) di tengah sehingga hasilnya
// selalu UTF-8 valid.
func TruncateUTF16(s string, maxUnits int) string {
	if maxUnits <= 0 {
		return ""
	}
	units := 0
	for byteIdx, r := range s {
		width := 1
		if r > 0xFFFF {
			width = 2
		}
		if units+width > maxUnits {
			return s[:byteIdx]
		}
		units += width
	}
	return s
}
