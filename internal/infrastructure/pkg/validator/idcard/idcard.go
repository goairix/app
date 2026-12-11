package idcard

import (
	"strings"
	"unicode/utf8"
)

// 校验系数
var cardCoefficient = [17]int64{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}

// 校验码
var checksum = [11]byte{'1', '0', 'X', '9', '8', '7', '6', '5', '4', '3', '2'}

// Check 身份证有效性验证
// @param idCard string 身份证号
func Check(idCard string) bool {
	if len(idCard) != 18 {
		return false
	}

	var sum int64
	for i := 0; i < 17; i++ {
		c := idCard[i]
		if c < '0' || c > '9' {
			return false
		}
		sum += cardCoefficient[i] * int64(c-'0')
	}

	last := idCard[17]
	if last == 'x' {
		last = 'X'
	}
	if (last < '0' || last > '9') && last != 'X' {
		return false
	}

	return last == checksum[sum%11]
}

// Hide 隐藏身份证号中间位数
// @param idCard string 身份证号
// @param symbol string 隐藏标示符号
func Hide(idCard, symbol string) string {
	if symbol == "" {
		symbol = "*"
	}

	symbol = strings.Repeat(symbol, 8)

	newIdCard := idCard
	if Check(idCard) {
		hideStr := idCard[4:14]
		newIdCard = strings.ReplaceAll(idCard, hideStr, symbol)
	}

	return newIdCard
}

// HideRealName 隐藏姓名
// @param realName string 姓名
// @param symbol string 隐藏标示符号
func HideRealName(realName, symbol string) string {
	if symbol == "" {
		symbol = "*"
	}
	length := utf8.RuneCountInString(realName)
	if length > 1 {
		name := []rune(realName)
		suffix := string(name[length-1])
		return strings.Repeat(symbol, length-1) + suffix
	}
	return realName
}

// weightedFactors 信用代码加权因子
var weightedFactors = []int64{1, 3, 9, 27, 19, 26, 16, 17, 20, 29, 25, 13, 8, 24, 10, 30, 28}

// availableBytes 可用字符，去掉了I,O,S,V,Z等字符
const availableBytes = "0123456789ABCDEFGHJKLMNPQRTUWXY"

var availableIndex = func() [256]int8 {
	var table [256]int8
	for i := range table {
		table[i] = -1
	}
	for i := 0; i < len(availableBytes); i++ {
		table[availableBytes[i]] = int8(i)
	}
	return table
}()

// CompanyCreditCodeCheck 企业统一社会信用代码有效性验证
func CompanyCreditCodeCheck(creditCode string) bool {
	if len(creditCode) != 18 {
		return false
	}

	var sum int64
	for i := 0; i < 17; i++ {
		pos := availableIndex[creditCode[i]]
		if pos < 0 {
			return false
		}
		sum += int64(pos) * weightedFactors[i] // 权重与加权因子相乘之和
	}

	seek := 31 - sum%31
	if seek == 31 {
		seek = 0
	}

	return availableBytes[seek] == creditCode[17]
}

// CompanyCreditCodeHide 隐藏企业统一社会信用代码中间位数
func CompanyCreditCodeHide(creditCode, symbol string) string {
	if symbol == "" {
		symbol = "*"
	}

	symbol = strings.Repeat(symbol, 14)

	newCreditCode := creditCode
	if CompanyCreditCodeCheck(creditCode) {
		hideStr := creditCode[1:17]
		newCreditCode = strings.ReplaceAll(creditCode, hideStr, symbol)
	}

	return newCreditCode
}

// CompanyNameHide 隐藏企业名称
// @param companyName string 企业名称
// @param symbol string 隐藏标示符号
func CompanyNameHide(companyName, symbol string) string {
	if symbol == "" {
		symbol = "*"
	}
	length := utf8.RuneCountInString(companyName)
	if length > 2 {
		name := []rune(companyName)
		var prefix string
		var suffix string
		if length > 4 {
			prefix = string(name[0:2])
			suffix = string(name[length-2:])
		} else {
			prefix = string(name[0])
			suffix = string(name[length-1])
		}
		return prefix + strings.Repeat(symbol, 14) + suffix
	}
	return companyName
}
