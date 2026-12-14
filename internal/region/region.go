// Package region detects a server's country from its display name
// (emoji flags, EN/RU country names, country codes) and groups nodes.
package region

import (
	"strings"
)

// flag emoji -> ISO code
var flagToCode = map[rune]rune{}
var codeByPair = func() map[string]string {
	m := map[string]string{}
	first := rune(0x1F1E6)
	for i := 0; i < 26; i++ {
		flagToCode[first+rune(i)] = rune('A' + i)
	}
	return m
}()

// DetectRegion returns a country name for a display name, or "".
func DetectRegion(name string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ""
	}
	runes := []rune(n)
	if len(runes) >= 2 && isFlag(runes[0]) && isFlag(runes[1]) {
		code := string(flagToCode[runes[0]]) + string(flagToCode[runes[1]])
		if cn, ok := codeToName[code]; ok {
			return cn
		}
	}
	upper := strings.ToUpper(n)
	for code, cn := range codeToName {
		if strings.HasPrefix(upper, code+" ") || strings.HasPrefix(upper, code+"-") ||
			strings.HasPrefix(upper, code+"|") || strings.HasPrefix(upper, "["+code+"]") {
			return cn
		}
	}
	// word match
	for _, w := range tokenize(n) {
		if cn, ok := wordToName[strings.ToLower(w)]; ok {
			return cn
		}
	}
	return ""
}

func isFlag(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

func tokenize(s string) []string {
	f := func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= 'а' && r <= 'я' || r >= 'А' && r <= 'Я')
	}
	return strings.FieldsFunc(s, f)
}

// codeToName covers the countries typically present in RU-market subscriptions.
var codeToName = map[string]string{
	"DE": "Германия", "NL": "Нидерланды", "FI": "Финляндия", "PL": "Польша", "FR": "Франция",
	"GB": "Великобритания", "US": "США", "SE": "Швеция", "NO": "Норвегия", "AT": "Австрия",
	"CH": "Швейцария", "CZ": "Чехия", "LT": "Литва", "LV": "Латвия", "EE": "Эстония",
	"ES": "Испания", "IT": "Италия", "PT": "Португалия", "IE": "Ирландия", "BE": "Бельгия",
	"TR": "Турция", "AE": "ОАЭ", "IL": "Израиль", "JP": "Япония", "KR": "Корея",
	"HK": "Гонконг", "SG": "Сингапур", "IN": "Индия", "CA": "Канада", "AU": "Австралия",
	"RU": "Россия", "UA": "Украина", "KZ": "Казахстан", "AM": "Армения", "GE": "Грузия",
	"MD": "Молдова", "BY": "Беларусь", "RO": "Румыния", "HU": "Венгрия", "BG": "Болгария",
	"GR": "Греция", "DK": "Дания", "IS": "Исландия", "LU": "Люксембург", "MT": "Мальта",
	"CY": "Кипр", "BR": "Бразилия", "MX": "Мексика", "AR": "Аргентина", "CL": "Чили",
	"ZA": "ЮАР", "TH": "Таиланд", "VN": "Вьетнам", "MY": "Малайзия", "ID": "Индонезия",
	"TW": "Тайвань", "CN": "Китай", "RS": "Сербия", "SK": "Словакия", "SI": "Словения",
	"HR": "Хорватия", "NZ": "Новая Зеландия",
}

var wordToName = func() map[string]string {
	m := map[string]string{}
	for code, name := range codeToName {
		m[strings.ToLower(name)] = name
		m[code] = name
	}
	extra := map[string]string{
		"германия": "Германия", "deutschland": "Германия", "germany": "Германия",
		"нидерланды": "Нидерланды", "netherlands": "Нидерланды", "holland": "Нидерланды",
		"финляндия": "Финляндия", "finland": "Финляндия",
		"польша": "Польша", "poland": "Польша",
		"франция": "Франция", "france": "Франция",
		"сша": "США", "usa": "США", "united states": "США", "америка": "США",
		"великобритания": "Великобритания", "uk": "Великобритания", "britain": "Великобритания", "england": "Великобритания",
		"швеция": "Швеция", "sweden": "Швеция",
		"турция": "Турция", "turkey": "Турция", "türkiye": "Турция",
		"япония": "Япония", "japan": "Япония",
		"гонконг": "Гонконг", "hong kong": "Гонконг", "hongkong": "Гонконг",
		"россия": "Россия", "russia": "Россия",
		"казахстан": "Казахстан", "kazakhstan": "Казахстан",
		"армения": "Армения", "armenia": "Армения",
		"австрия": "Австрия", "austria": "Австрия",
		"швейцария": "Швейцария", "switzerland": "Швейцария",
		"чехия": "Чехия", "czech": "Чехия", "czechia": "Чехия",
		"испания": "Испания", "spain": "Испания",
		"италия": "Италия", "italy": "Италия",
		"Канада": "Канада", "canada": "Канада",
		"австралия": "Австралия", "australia": "Австралия",
		"сингапур": "Сингапур", "singapore": "Сингапур",
		"оаэ": "ОАЭ", "uae": "ОАЭ", "emirates": "ОАЭ",
		"израиль": "Израиль", "israel": "Израиль",
		"индия": "Индия", "india": "Индия",
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}()

// Flag returns the emoji flag for a country name, "" if unknown.
func Flag(country string) string {
	for code, name := range codeToName {
		if name == country {
			if len(code) == 2 {
				a, b := rune(code[0]-'A')+0x1F1E6, rune(code[1]-'A')+0x1F1E6
				return string(a) + string(b)
			}
		}
	}
	return ""
}
