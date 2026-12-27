package pulse

// Пульс отвечает в формате protobuf, но схему МИРЭА не публикует. Номера полей взяты из кода самого сайта,
// поэтому здесь только чтение по номерам. Всё непонятное пропускаем, битый ответ — ошибка, а не паника.

import (
	"encoding/binary"
	"errors"
	"time"
)

var errProto = errors.New("Пульс прислал непонятный ответ")

type field struct {
	num int
	val uint64 // для чисел
	raw []byte // для строк и вложенных сообщений
	sub bool   // это raw, а не val
}

type message []field

func parse(data []byte) (message, error) {
	var m message
	for len(data) > 0 {
		key, n := binary.Uvarint(data)
		if n <= 0 || key>>3 == 0 || key>>3 > 1<<29 {
			return nil, errProto
		}
		data = data[n:]
		f := field{num: int(key >> 3)}
		size := 0
		switch key & 7 {
		case 0:
			if f.val, n = binary.Uvarint(data); n <= 0 {
				return nil, errProto
			}
			size = n
		case 1:
			size = 8
		case 5:
			size = 4
		case 2:
			l, n := binary.Uvarint(data)
			if n <= 0 || l > uint64(len(data)-n) {
				return nil, errProto
			}
			data = data[n:]
			f.sub, size = true, int(l)
		default:
			return nil, errProto
		}
		if size > len(data) {
			return nil, errProto
		}
		if f.sub {
			f.raw = data[:size]
		}
		data = data[size:]
		m = append(m, f)
	}
	return m, nil
}

// all — вложенные сообщения с этим номером. Те, что не разобрались, пропускаем.
func (m message) all(num int) (list []message) {
	for _, f := range m {
		if f.num == num && f.sub {
			if x, err := parse(f.raw); err == nil {
				list = append(list, x)
			}
		}
	}
	return list
}

// at идёт вглубь по номерам полей. Чего нет — пустое сообщение.
func (m message) at(path ...int) message {
	for _, num := range path {
		list := m.all(num)
		if len(list) == 0 {
			return nil
		}
		m = list[0]
	}
	return m
}

// has — поле есть, даже если оно пустое: так Пульс записывает варианты вроде «был» и «не был».
func (m message) has(num int) bool {
	for _, f := range m {
		if f.num == num {
			return true
		}
	}
	return false
}

func (m message) str(num int) string {
	for _, f := range m {
		if f.num == num && f.sub {
			return string(f.raw)
		}
	}
	return ""
}

func (m message) int(num int) int64 {
	for _, f := range m {
		if f.num == num && !f.sub {
			return int64(f.val)
		}
	}
	return 0
}

// ints — список чисел: каждое отдельным полем или все вместе.
func (m message) ints(num int) (list []int) {
	for _, f := range m {
		switch {
		case f.num != num:
		case !f.sub:
			list = append(list, int(f.val))
		default:
			for raw := f.raw; len(raw) > 0; {
				v, n := binary.Uvarint(raw)
				if n <= 0 {
					break
				}
				list, raw = append(list, int(v)), raw[n:]
			}
		}
	}
	return list
}

func (m message) time(num int) time.Time {
	if s := m.at(num).int(1); s > 0 {
		return time.Unix(s, 0)
	}
	return time.Time{}
}

// ---------- запросы ----------

func putInt(b []byte, num int, v uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(b, uint64(num)<<3), v)
}

func putBytes[T string | []byte](b []byte, num int, v T) []byte {
	b = binary.AppendUvarint(binary.AppendUvarint(b, uint64(num)<<3|2), uint64(len(v)))
	return append(b, v...)
}
