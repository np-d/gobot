package form

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

func invalid(key, msg string) error { return &ValidationError{Key: key, Msg: msg} }

func parseString(_ FieldInfo, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", invalid("error.empty", "valor vazio")
	}
	return s, nil
}

func parseInt(_ FieldInfo, s string) (int, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, invalid("error.invalid_int", "não é um número inteiro")
	}
	return n, nil
}

func parseFloat(_ FieldInfo, s string) (float64, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	s = strings.ReplaceAll(s, ",", ".")
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, invalid("error.invalid_number", "não é um número")
	}
	return n, nil
}

func parseBool(_ FieldInfo, s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "sim", "s", "yes", "y", "true", "1", "verdadeiro":
		return true, nil
	case "não", "nao", "n", "no", "false", "0", "falso":
		return false, nil
	}
	return false, invalid("error.invalid_bool", "responda sim ou não")
}

var dateLayouts = []string{"2006-01-02", "02/01/2006", "2/1/2006", "02-01-2006", "02/01/06", "2/1/06"}

func parseDate(_ FieldInfo, s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, l := range dateLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, invalid("error.invalid_date", "data inválida")
}

var timeRe = regexp.MustCompile(`^(\d{1,2})(?:[:h](\d{2})?)?$`)

func parseTimeOfDay(_ FieldInfo, s string) (TimeOfDay, error) {
	m := timeRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return TimeOfDay{}, invalid("error.invalid_time", "hora inválida")
	}
	h, _ := strconv.Atoi(m[1])
	min := 0
	if m[2] != "" {
		min, _ = strconv.Atoi(m[2])
	}
	if h > 23 || min > 59 {
		return TimeOfDay{}, invalid("error.invalid_time", "hora inválida")
	}
	return TimeOfDay{Hour: h, Minute: min}, nil
}

var durTokenRe = regexp.MustCompile(`(\d+(?:[.,]\d+)?)\s*(dias?|d|horas?|hs?|h|minutos?|mins?|m|segundos?|segs?|s)`)

var hmRe = regexp.MustCompile(`^(\d+)h(\d{1,2})$`)

func parseDuration(_ FieldInfo, s string) (time.Duration, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d, nil
	}
	if m := hmRe.FindStringSubmatch(s); m != nil {
		h, _ := strconv.Atoi(m[1])
		min, _ := strconv.Atoi(m[2])
		return time.Duration(h)*time.Hour + time.Duration(min)*time.Minute, nil
	}
	rest := s
	var total time.Duration
	found := false
	for _, m := range durTokenRe.FindAllStringSubmatch(s, -1) {
		n, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", "."), 64)
		if err != nil {
			continue
		}
		var unit time.Duration
		switch m[2][0] {
		case 'd':
			unit = 24 * time.Hour
		case 'h':
			unit = time.Hour
		case 'm':
			unit = time.Minute
		case 's':
			unit = time.Second
		}
		total += time.Duration(n * float64(unit))
		rest = strings.Replace(rest, m[0], "", 1)
		found = true
	}
	rest = strings.Trim(strings.NewReplacer(" ", "", "e", "", ",", "").Replace(rest), " ")
	if !found || rest != "" || total <= 0 {
		return 0, invalid("error.invalid_duration", "duração inválida")
	}
	return total, nil
}

func parseOneOf(i FieldInfo, s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, o := range i.Options {
		if strings.ToLower(o.ID) == s || (o.Description != "" && strings.ToLower(o.Description) == s) {
			return o.ID, nil
		}
	}
	return "", invalid("error.invalid_option", "opção inválida")
}
