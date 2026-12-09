package notify

import (
	"strconv"
	"strings"
	"time"
)

// IST is Indian Standard Time. Dates shown to customers use it; storage stays in UTC.
var IST = loadIST()

func loadIST() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}

// Rupees formats paise as "Rs 1,23,456.78" with Indian digit grouping. Integer arithmetic only.
func Rupees(paise int64) string {
	neg := paise < 0
	if neg {
		paise = -paise
	}
	whole, frac := paise/100, paise%100
	s := groupIndian(strconv.FormatInt(whole, 10)) + "." + pad2(frac)
	if neg {
		s = "-" + s
	}
	return "Rs " + s
}

// Grams formats milligrams as grams with three decimals, for example 1500 -> "1.500 g". The sign is dropped:
// a receipt says what moved, and the wording says in which direction.
func Grams(mg int64) string {
	if mg < 0 {
		mg = -mg
	}
	frac := strconv.FormatInt(mg%1000, 10)
	frac = strings.Repeat("0", 3-len(frac)) + frac
	return strconv.FormatInt(mg/1000, 10) + "." + frac + " g"
}

// When formats a time in IST.
func When(t time.Time) string { return t.In(IST).Format("02 Jan 2006, 3:04 PM") + " IST" }

func pad2(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

// groupIndian puts commas as 12,34,567: the last three digits, then pairs.
func groupIndian(digits string) string {
	if len(digits) <= 3 {
		return digits
	}
	head, tail := digits[:len(digits)-3], digits[len(digits)-3:]
	var parts []string
	for len(head) > 2 {
		parts = append([]string{head[len(head)-2:]}, parts...)
		head = head[:len(head)-2]
	}
	if head != "" {
		parts = append([]string{head}, parts...)
	}
	return strings.Join(parts, ",") + "," + tail
}

// ReceiptKind maps the Receipt.Kind of a ledger flow to its message kind.
func ReceiptKind(receiptKind string) (string, bool) {
	switch receiptKind {
	case "counter_credit":
		return KindReceiptCounterCredit, true
	case "withdrawal":
		return KindReceiptWithdrawal, true
	}
	return "", false
}

// ReceiptParams are the template parameters of a receipt.
func ReceiptParams(r Receipt, shop string) map[string]string {
	return map[string]string{
		"shop": shop, "metal": r.Metal, "quantity": Grams(r.QuantityMg), "paid": Rupees(absInt(r.PaidPaise)),
		"date": When(r.IssuedAt), "reference": r.Reference, "balance": Grams(r.BalanceMg),
	}
}

func absInt(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
