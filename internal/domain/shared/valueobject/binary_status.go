package valueobject

// BinaryStatus 表示是或否，零值为否。
type BinaryStatus uint8

const (
	BinaryStatusTrue  BinaryStatus = 1 // 是
	BinaryStatusFalse BinaryStatus = 0 // 否
)

// Bool 将非零状态视为真。
func (s BinaryStatus) Bool() bool {
	return s > 0
}

// Uint 返回状态的数值编码。
func (s BinaryStatus) Uint() uint8 {
	return uint8(s)
}

// BinaryStatusByBool 将真假转换为标准的 1 或 0。
func BinaryStatusByBool(status bool) BinaryStatus {
	if status {
		return BinaryStatusTrue
	}
	return BinaryStatusFalse
}

// BinaryStatusByUint 兼容历史编码，将任意非零值归一为 1。
func BinaryStatusByUint(status uint8) BinaryStatus {
	return BinaryStatusByBool(status != 0)
}
