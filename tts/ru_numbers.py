"""Numbers to Russian words for TTS models that read Cyrillic only (Vosk): «23» -> «двадцать три»."""
import re

_UNITS_M = ["ноль", "один", "два", "три", "четыре", "пять", "шесть", "семь", "восемь", "девять"]
_UNITS_F = ["ноль", "одна", "две", "три", "четыре", "пять", "шесть", "семь", "восемь", "девять"]
_TEENS = ["десять", "одиннадцать", "двенадцать", "тринадцать", "четырнадцать", "пятнадцать", "шестнадцать",
          "семнадцать", "восемнадцать", "девятнадцать"]
_TENS = ["", "", "двадцать", "тридцать", "сорок", "пятьдесят", "шестьдесят", "семьдесят", "восемьдесят", "девяносто"]
_HUNDREDS = ["", "сто", "двести", "триста", "четыреста", "пятьсот", "шестьсот", "семьсот", "восемьсот", "девятьсот"]


def _triad(n, fem=False):
    out = []
    h, r = divmod(n, 100)
    if h:
        out.append(_HUNDREDS[h])
    if 10 <= r < 20:
        out.append(_TEENS[r - 10])
    else:
        t, u = divmod(r, 10)
        if t:
            out.append(_TENS[t])
        if u:
            out.append((_UNITS_F if fem else _UNITS_M)[u])
    return out


def _plural(n, one, few, many):
    n %= 100
    if 11 <= n <= 14:
        return many
    return {1: one, 2: few, 3: few, 4: few}.get(n % 10, many)


def int_words(n):
    if n == 0:
        return "ноль"
    words = []
    if n < 0:
        words.append("минус")
        n = -n
    if n >= 1_000_000:
        m, n = divmod(n, 1_000_000)
        words += _triad(m) + [_plural(m, "миллион", "миллиона", "миллионов")]
    if n >= 1000:
        k, n = divmod(n, 1000)
        words += _triad(k, fem=True) + [_plural(k, "тысяча", "тысячи", "тысяч")]
    if n:
        words += _triad(n)
    return " ".join(words)


def numbers_to_words(text):
    def dec(m):
        a, b = m.group(1), m.group(2)
        return f"{int_words(int(a))} и {' '.join(_UNITS_M[int(c)] for c in b)}"
    text = re.sub(r"(?<![\w\d])[-−](?=\d)", "минус ", text)
    text = re.sub(r"(?<!\d)(\d{1,9})[.,](\d{1,3})(?!\d)", dec, text)
    text = re.sub(r"\d{1,9}", lambda m: int_words(int(m.group(0))), text)
    return text.replace("%", " процентов").replace("°", " градусов")
