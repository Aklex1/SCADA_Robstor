package core

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"scada/internal/config"
)

// Voice assistant (default name «Искра», renamed in «Настройки»): parsing of Russian phrases into commands.
// The browser does speech-to-text (Web Speech API) and speaks the answer; SCADA understands the text,
// checks rights and executes.

const VoiceName = "Искра"

// WakeForms: the assistant's name in the case forms a phrase may start with («Искра», «Искру», «Робину»…).
func WakeForms(name string) []string {
	n := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(name), "ё", "е"))
	if n == "" {
		return nil
	}
	r := []rune(n)
	base := string(r[:len(r)-1])
	out := []string{n}
	switch r[len(r)-1] {
	case 'а':
		out = append(out, base+"ы", base+"е", base+"у", base+"ой", base+"и")
	case 'я':
		out = append(out, base+"и", base+"е", base+"ю", base+"ей")
	case 'й', 'ь':
		out = append(out, base+"я", base+"ю", base+"е", base+"ем")
	default:
		out = append(out, n+"а", n+"у", n+"е", n+"ом")
	}
	return out
}

type VoiceIntent struct {
	Action    string   `json:"action"` // on | off | open | close | stop | set_speed | set_temperature | query_temp | query_on | help | undo | yes | no | joke | unknown
	Value     float64  `json:"value,omitempty"`
	Targets   []string `json:"targets,omitempty"`   // node ids
	Ambiguous []string `json:"ambiguous,omitempty"` // node ids when the name is not unique
	Location  string   `json:"location,omitempty"`
	Segment   string   `json:"segment,omitempty"` // a section named in the phrase («освещение разработчики»)
	Unsure    bool     `json:"unsure,omitempty"`  // some words were not understood: ask before executing
	AskLocation bool   `json:"ask_location,omitempty"` // the same thing in several locations: ask which one
	All       bool     `json:"all,omitempty"`
	Text      string   `json:"text"` // normalized phrase
}

// VoiceNode: what the parser may address (already filtered by the user's rights/visibility).
type VoiceNode struct {
	ID, Name, Alias, Zone, Location, LocationName, Kind, System string
	Unit                                                        string
	Segment, SegmentName                                        string // section of the location
	Code                                                        string // device code from its id: «rt6», «r6» (curtains)
	LocAlias, SegAlias                                          string // other names for the voice (admin), comma separated
}

// generic words of section names: they say what, not which («Освещение Robstor разработчики» -> «разработчики»)
func genericSegWord(s string) bool {
	return len([]rune(s)) < 4 || hasPrefixAny(s, "освещ", "просвещ", "свет", "ламп", "климат", "вентил", "отоплен", "кондиц", "штор", "жалюз",
		"robstor", "робстор", "систем", "прибор", "устройств", "питан")
}

var (
	punctRe = regexp.MustCompile(`[^\p{L}\p{N}\s.,]+`)
	spaceRe = regexp.MustCompile(`\s+`)
	numRe   = regexp.MustCompile(`^\d+([.,]\d+)?$`)
)

// Latin device codes as speech recognition writes them: «р 6», «эр 6», «R 6» -> r6; «рт 6», «эр тэ 6» -> rt6
var codeRe = regexp.MustCompile(`^(r|rt)\d+$`)

var rowRe = regexp.MustCompile(`(верхн|нижн)[а-я]*`)

var (
	rtCodeRe = regexp.MustCompile(`(^|\s)(rt|рт|эртэ|эр тэ|р т|r t)\s?(\d+)`)
	rCodeRe  = regexp.MustCompile(`(^|\s)(r|р|эр)\s?(\d+)`)
)

func normPhrase(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "ё", "е"))
	s = punctRe.ReplaceAllString(s, " ")
	s = strings.NewReplacer(",", " ", "%", " процентов ", "лаундж", "lounge", "лаунж", "lounge", "лаундже", "lounge").Replace(s)
	s = rowRe.ReplaceAllStringFunc(s, func(w string) string { // «верхний ряд» = curtains «Верх N», «нижний» = «Низ N»
		if strings.HasPrefix(w, "верхн") {
			return "верх"
		}
		return "низ"
	})
	s = spaceRe.ReplaceAllString(strings.TrimSpace(s), " ")
	s = rtCodeRe.ReplaceAllString(s, "${1}rt${3}")
	s = rCodeRe.ReplaceAllString(s, "${1}r${3}")
	return s
}

// stripWake removes the assistant's name at the start of the phrase.
func stripWake(s string, wake []string) string {
	for _, w := range wake {
		if s == w {
			return ""
		}
		if strings.HasPrefix(s, w+" ") {
			return strings.TrimSpace(s[len(w):])
		}
	}
	return s
}

// stem: a crude Russian stem — enough to match «переговорной» with «переговорная», «лампу» with «лампа».
func stem(w string) string {
	r := []rune(w)
	if numRe.MatchString(w) {
		return strings.Replace(w, ",", ".", 1)
	}
	switch {
	case len(r) >= 7:
		return string(r[:len(r)-2])
	case len(r) >= 5:
		return string(r[:len(r)-1])
	}
	return w
}

func stems(s string) []string {
	var out []string
	for _, w := range strings.Fields(normPhrase(s)) {
		out = append(out, stem(w))
	}
	return out
}

func hasPrefixAny(w string, pre ...string) bool {
	for _, p := range pre {
		if strings.HasPrefix(w, p) {
			return true
		}
	}
	return false
}

// words that are never part of a device name
var voiceStop = map[string]bool{"в": true, "во": true, "на": true, "и": true, "у": true, "с": true, "пожалуйста": true, "мне": true, "все": true,
	"весь": true, "всю": true, "всех": true, "всё": true, "это": true, "там": true, "тут": true, "здесь": true, "давай": true, "можешь": true,
	"процентов": true, "процента": true, "процент": true, "градусов": true, "градуса": true, "градус": true, "скорость": true, "скорости": true,
	"температуру": true, "температура": true, "уставку": true, "режим": true, "сейчас": true, "пж": true, "плиз": true}

// prepositions are never glued to a neighbour («свет в» is not a name); «и» is (often a split name: «и кром»)
var prepositions = map[string]bool{"в": true, "во": true, "на": true, "с": true, "со": true, "у": true, "к": true, "по": true, "из": true, "за": true}

func ParseVoice(text string, nodes []VoiceNode, wake []string) VoiceIntent {
	if strings.Contains(text, ",") || strings.Contains(" "+strings.ToLower(text)+" ", " и ") {
		if in, ok := parseList(stripWake(normPhrase(strings.ReplaceAll(text, ",", " и ")), wake), nodes); ok {
			return in
		}
	}
	t := stripWake(normPhrase(text), wake)
	in := VoiceIntent{Action: "unknown", Text: t}
	words := strings.Fields(t)
	if len(words) == 0 {
		in.Action = "help"
		return in
	}
	// answer to «Выключить 23 прибора? Скажите да или нет»
	if len(words) <= 3 {
		switch {
		case words[0] == "да" || hasPrefixAny(words[0], "подтвержд", "выполня") || t == "давай" || t == "конечно":
			in.Action = "yes"
			return in
		case words[0] == "нет" || t == "не надо" || t == "не нужно" || hasPrefixAny(words[0], "отстав"):
			in.Action = "no"
			return in
		}
	}
	// easter egg: «Искра, пошути», «расскажи анекдот», «развесели»
	for _, w := range words {
		if hasPrefixAny(w, "пошут", "шутк", "шути", "анекдот", "развесел", "рассмеш") {
			in.Action = "joke"
			return in
		}
	}
	// «отмени последнюю команду», «верни как было», «отмена»: undo the previous voice command
	if j := " " + t + " "; hasPrefixAny(words[0], "отмен") || strings.Contains(j, " отмени ") || strings.Contains(j, " верни как было") ||
		strings.Contains(j, " верни обратно") || strings.Contains(j, " верни все ") || strings.Contains(j, " верни всё ") {
		in.Action = "undo"
		return in
	}
	// number in the phrase (speed %, temperature)
	num, hasNum := 0.0, false
	for _, w := range words {
		if numRe.MatchString(w) {
			num, _ = strconv.ParseFloat(strings.Replace(w, ",", ".", 1), 64)
			hasNum = true
		}
	}
	// action by the verb
	verbIdx := -1
	for i, w := range words {
		a := ""
		switch {
		case hasPrefixAny(w, "включ", "зажг", "запуст"):
			a = "on"
		case hasPrefixAny(w, "выключ", "отключ", "погас", "потуш"):
			a = "off"
		case hasPrefixAny(w, "откр", "подним"):
			a = "open"
		case hasPrefixAny(w, "закр", "опуст"):
			a = "close"
		case hasPrefixAny(w, "останов", "стоп"):
			a = "stop"
		case hasPrefixAny(w, "постав", "сдела", "установ", "выстав", "измен"):
			a = "set"
		case w == "какая" || w == "какой" || w == "сколько":
			a = "query"
		case w == "что" && i+1 < len(words) && hasPrefixAny(words[i+1], "включ", "работ", "горит"):
			in.Action = "query_on"
			verbIdx = i + 1
		case hasPrefixAny(w, "помощ", "умееш", "помоги", "команды", "подскаж"),
			w == "можешь" && i > 0 && words[i-1] == "ты" && (i < 2 || words[i-2] == "что"), // «что ты можешь»
			w == "что" && len(words) == 1:
			in.Action = "help"
			return in
		}
		if a != "" && verbIdx < 0 {
			in.Action, verbIdx = a, i
		}
	}
	joined := " " + t + " "
	switch in.Action {
	case "set":
		switch {
		case hasNum && (strings.Contains(joined, "градус") || strings.Contains(joined, "температур") || strings.Contains(joined, "уставк")):
			in.Action, in.Value = "set_temperature", num
		case hasNum:
			in.Action, in.Value = "set_speed", num
		default:
			in.Action = "unknown"
		}
	case "query":
		if strings.Contains(joined, "температур") || strings.Contains(joined, "градус") {
			in.Action = "query_temp"
		} else {
			in.Action = "unknown"
		}
	}
	if in.Action == "unknown" {
		return in
	}
	in.All = strings.Contains(joined, " весь ") || strings.Contains(joined, " все ") || strings.Contains(joined, " всё ") || strings.Contains(joined, " всю ")

	// location mentioned?
	locStems := map[string]string{} // stem -> location id
	locNames := map[string]string{}
	for _, n := range nodes {
		locNames[n.Location] = n.LocationName
		for _, s := range stems(n.LocationName + " " + n.LocAlias) {
			if len([]rune(s)) >= 3 {
				locStems[s] = n.Location
			}
		}
	}
	// section names / other names: word stem -> section ids
	segStems := map[string][]string{}
	segLoc := map[string]string{}
	for _, n := range nodes {
		if n.Segment == "" || segLoc[n.Segment] != "" {
			continue
		}
		segLoc[n.Segment] = n.Location
		for _, s := range stems(n.SegmentName + " " + n.SegAlias) {
			if !genericSegWord(s) {
				segStems[s] = append(segStems[s], n.Segment)
			}
		}
	}
	// a word that is part of some device name stays a device word (zones don't count: «разработчики»
	// is both a curtain zone and the lighting section)
	deviceWord := func(s string) bool {
		for _, n := range nodes {
			n.Zone = ""
			if matchScore([]string{s}, n) > 0 {
				return true
			}
		}
		return false
	}
	// «шторы …» looks among curtain sections only, other phrases among the rest
	curtainPhrase := false
	for _, w := range words {
		if hasPrefixAny(w, "штор", "жалюз", "рулон", "портьер", "занавес", "ряд") {
			curtainPhrase = true
		}
	}
	segCurtain := map[string]bool{}
	for _, n := range nodes {
		if n.Segment != "" {
			segCurtain[n.Segment] = hasCurtainWord(n.SegmentName) || n.System == "curtains"
		}
	}
	// «включи/выключи» never means a curtain section, «открой/закрой» only a curtain section
	if in.Action == "open" || in.Action == "close" {
		curtainPhrase = true
	}
	var segHits []string
	var rest []string
	// speech recognition splits unusual names («Икром» -> «и кром»): joined neighbours are also tried
	var joined2 []string
	for i := 0; i+1 < len(words); i++ {
		if i == verbIdx || i+1 == verbIdx || numRe.MatchString(words[i]) || numRe.MatchString(words[i+1]) {
			continue
		}
		a, b := words[i], words[i+1]
		if prepositions[a] || prepositions[b] || hasPrefixAny(a, "свет", "освещ", "просвещ", "ламп") || hasPrefixAny(b, "свет", "освещ", "просвещ", "ламп") {
			continue
		}
		if (len([]rune(a)) <= 3 || len([]rune(b)) <= 3) && len([]rune(a+b)) >= 5 {
			joined2 = append(joined2, stem(a+b))
		}
	}
	for i, w := range words {
		if i == verbIdx || voiceStop[w] {
			continue
		}
		s := stem(w)
		if in.Location == "" {
			if id := matchLoc(s, locStems); id != "" {
				in.Location = id
				continue
			}
		}
		if ids := matchSeg(s, segStems); len(ids) > 0 && !deviceWord(s) {
			var keep []string
			for _, id := range ids {
				if segCurtain[id] == curtainPhrase {
					keep = append(keep, id)
				}
			}
			if len(keep) > 0 {
				segHits = append(segHits, keep...)
				continue
			}
		}
		rest = append(rest, s)
	}
	// the section named most often (inside the named location, if any)
	if len(segHits) > 0 {
		cnt, best := map[string]int{}, 0
		for _, id := range segHits {
			if in.Location != "" && segLoc[id] != in.Location {
				continue
			}
			cnt[id]++
			if cnt[id] > best || (cnt[id] == best && id < in.Segment) {
				best, in.Segment = cnt[id], id
			}
		}
		if in.Segment != "" {
			in.Location = segLoc[in.Segment]
		}
	}
	// "свет / освещение / лампы" = lighting
	lightWord, curtainWord := false, false
	var target []string
	for _, s := range rest {
		if hasPrefixAny(s, "штор", "жалюз", "рулон", "портьер", "занавес", "ряд") { // «шторы» = the curtains of the place
			curtainWord = true
			continue
		}
		if hasPrefixAny(s, "свет", "освещ", "просвещ", "ламп", "люстр") { // «просвещение»: misheard «освещение»
			lightWord = true
			continue
		}
		if numRe.MatchString(s) && (in.Action == "set_speed" || in.Action == "set_temperature") {
			continue
		}
		target = append(target, s)
	}
	pool := nodes
	if in.Location != "" {
		pool = nil
		for _, n := range nodes {
			if n.Location == in.Location && (in.Segment == "" || n.Segment == in.Segment) {
				pool = append(pool, n)
			}
		}
	}
	switch in.Action {
	case "query_on":
		for _, n := range pool {
			in.Targets = append(in.Targets, n.ID)
		}
		return in
	case "query_temp":
		if in.Location == "" && (strings.Contains(joined, " улиц") || strings.Contains(joined, " снаружи") || strings.Contains(joined, " за окном") || strings.Contains(joined, " наружн")) {
			in.Targets = []string{StreetID}
			return in
		}
		for _, n := range pool {
			if n.Kind == "sensor" && (n.Unit == "°C" || n.Unit == "") && (len(target) == 0 || matchScore(target, n) > 0) {
				in.Targets = append(in.Targets, n.ID)
			}
		}
		if len(in.Targets) == 0 { // no room sensors: the air conditioners' own room temperature
			for _, n := range pool {
				if n.Kind == "climate" && (len(target) == 0 || matchScore(target, n) > 0) {
					in.Targets = append(in.Targets, n.ID)
				}
			}
		}
		return in
	}
	// a section without a device name: everything controllable in it («выключи разработчиков»)
	if in.Segment != "" && len(target) > 0 { // leftover words that name nothing in the section (misheard) are dropped
		hit := false
		for _, n := range pool {
			if matchScore(target, n) > 0 || matchScore(joined2, n) > 0 {
				hit = true
			}
		}
		if !hit {
			target, in.Unsure = nil, true
		}
	}
	if in.Segment != "" && len(target) == 0 && !lightWord {
		for _, n := range pool {
			if n.Kind != "sensor" && n.Kind != "power" {
				in.Targets = append(in.Targets, n.ID)
			}
		}
		in.All = true
		return in
	}
	// «закрой шторы (в офисе)», «открой шторы у архитекторов»: curtains of the place / zone
	if curtainWord && controlActions[in.Action] {
		var cs []VoiceNode
		named := false // sections called «Шторы…» first (not security shutters in the same system)
		for _, n := range pool {
			if n.System == "curtains" && (n.Kind == "cover" || n.Kind == "action") && hasCurtainWord(n.SegmentName) {
				named = true
			}
		}
		for _, n := range pool {
			if n.System != "curtains" || (n.Kind != "cover" && n.Kind != "action") || (named && !hasCurtainWord(n.SegmentName)) {
				continue
			}
			cs = append(cs, n)
		}
		if len(target) > 0 { // «штору lounge r6»: the best matching curtains only
			best := 0
			for _, n := range cs {
				if sc := matchScore(target, n); sc > best {
					best = sc
				}
			}
			var bestCs []VoiceNode
			for _, n := range cs {
				if best > 0 && matchScore(target, n) == best {
					bestCs = append(bestCs, n)
				}
			}
			cs = bestCs
		}
		// curtains in several locations and no place named: never guess — ask where
		locs := map[string]string{}
		for _, n := range cs {
			locs[n.Location] = n.LocationName
		}
		if len(locs) > 1 && in.Location == "" {
			for _, n := range cs {
				in.Ambiguous = append(in.Ambiguous, n.ID)
			}
			in.AskLocation = true
			return in
		}
		// group buttons («Все портьеры», «Все рулонные») instead of each curtain's up/down buttons
		var groups []VoiceNode
		for _, n := range cs {
			if n.Kind == "action" && strings.HasPrefix(strings.ToLower(n.Name), "все ") {
				groups = append(groups, n)
			}
		}
		if len(groups) > 0 && len(target) == 0 {
			cs = groups
		}
		for _, n := range cs {
			in.Targets = append(in.Targets, n.ID)
		}
		in.All = len(cs) > 1
		in.Unsure = len(cs) > 1 // several curtains move only after «да»
		return in // a phrase about curtains never falls through to lamps («штору 6» is not «линия 6»)
	}
	// "весь свет (в офисе)" / "свет в офисе" without a name
	if lightWord && (in.All || len(target) == 0) {
		for _, n := range pool {
			if n.System == "lighting" && n.Kind != "sensor" {
				in.Targets = append(in.Targets, n.ID)
			}
		}
		in.All = true
		return in
	}
	// best match by name
	best, cands := 0, []VoiceNode{}
	for _, n := range pool {
		if n.Kind == "sensor" || n.Kind == "power" {
			continue
		}
		sc := matchScore(target, n)
		if j := matchScore(joined2, n); j > sc {
			sc = j
		}
		if lightWord && n.System == "lighting" {
			sc++
		}
		switch {
		case sc > best:
			best, cands = sc, []VoiceNode{n}
		case sc == best && sc > 0:
			cands = append(cands, n)
		}
	}
	if best == 0 || (lightWord && best == 1 && len(target) > 0) {
		return in // nothing named matched
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].Name < cands[j].Name })
	ids := make([]string, len(cands))
	for i, c := range cands {
		ids[i] = c.ID
	}
	if len(cands) > 1 && !in.All && pluralSpoken(words, cands) { // «включи облака» = all of them
		in.All = true
	}
	if len(cands) > 1 && !in.All { // only the zone was named («свет у проектировщиков»): the whole zone
		zoneOnly, zone := true, cands[0].Zone
		for _, c := range cands {
			bare := c
			bare.Zone = ""
			if c.Zone == "" || c.Zone != zone || matchScore(target, bare) > 0 {
				zoneOnly = false
				break
			}
		}
		if zoneOnly {
			in.All = true
		}
	}
	if len(cands) == 1 || in.All {
		in.Targets = ids
	} else {
		in.Ambiguous = ids
	}
	return in
}

// matchSeg: sections whose name/other name contains the word (any case form).
func matchSeg(s string, segStems map[string][]string) []string {
	if ids, ok := segStems[s]; ok {
		return ids
	}
	if len([]rune(s)) < 5 {
		return nil
	}
	var out []string
	for ss, ids := range segStems {
		if len([]rune(ss)) >= 5 && (strings.HasPrefix(s, ss) || strings.HasPrefix(ss, s)) {
			out = append(out, ids...)
		}
	}
	return out
}

// matchLoc: a phrase word that is a form of a location name («в ресторане» -> «Ресторан»).
func matchLoc(s string, locStems map[string]string) string {
	if id, ok := locStems[s]; ok {
		return id
	}
	if len([]rune(s)) < 4 {
		return ""
	}
	for ls, id := range locStems {
		if len([]rune(ls)) >= 4 && (strings.HasPrefix(s, ls) || strings.HasPrefix(ls, s)) {
			return id
		}
	}
	return ""
}

// matchScore: how many words of the phrase are found in the device name/alias/zone;
// numbers must match exactly («линия 1» is not «линия 10»).
func matchScore(target []string, n VoiceNode) int {
	name := map[string]bool{}
	nums := map[string]bool{}
	zone := map[string]bool{}
	for _, src := range []string{n.Name, n.Alias, n.Zone} {
		for _, s := range stems(src) {
			if numRe.MatchString(s) {
				nums[s] = true
			} else {
				name[s] = true
			}
		}
	}
	for _, s := range stems(n.Zone) {
		zone[s] = true
	}
	if n.Code != "" { // «rt6» names the device and its number
		name[n.Code] = true
	}
	score, nameHit := 0, false
	for _, t := range target {
		if numRe.MatchString(t) {
			if !nums[t] {
				return 0
			}
			score += 2
			continue
		}
		if name[t] {
			score++
			if !zone[t] && t != "верх" && t != "низ" { // a row word is not a device name: «верх у lounge» = the whole row
				nameHit = true
			}
			continue
		}
		for s := range name { // a longer/shorter form of the same word, or one misheard letter
			rs, rt := []rune(s), []rune(t)
			if len(rs) >= 4 && len(rt) >= 4 && (strings.HasPrefix(s, t) || strings.HasPrefix(t, s) || levenshtein(rs, rt) <= 1) {
				score++
				if !zone[s] {
					nameHit = true
				}
				break
			}
		}
	}
	if len(nums) > 0 && score > 0 && nameHit { // a numbered device needs its number (not when only its zone was named)
		has := false
		for _, t := range target {
			if nums[t] || (n.Code != "" && t == n.Code) {
				has = true
			}
		}
		if !has {
			return 0
		}
	}
	return score
}

// VoiceNodes: what the user may address by voice. names: other names of locations/sections (id -> "a, b").
func VoiceNodes(p *config.Plant, visible func(loc string) bool, alias func(id string) string, names map[string]string) []VoiceNode {
	var out []VoiceNode
	for _, f := range p.Floors {
		for _, l := range f.Locations {
			if !visible(l.ID) {
				continue
			}
			for _, s := range l.Segments {
				for _, n := range s.Nodes {
					if n.Hidden {
						continue
					}
					code := ""
					if codeRe.MatchString(n.ID) {
						code = n.ID
					}
					out = append(out, VoiceNode{Code: code, ID: n.FullID, Name: n.Name, Alias: alias(n.FullID), Zone: n.Zone, Location: l.ID,
						LocationName: l.Name, Kind: n.Kind, System: s.System, Unit: n.Unit, Segment: s.FullID, SegmentName: s.Name,
						LocAlias: names[l.ID], SegAlias: names[s.FullID]})
				}
			}
		}
	}
	return out
}

func levenshtein(a, b []rune) int {
	if d := len(a) - len(b); d > 1 || d < -1 {
		return 2
	}
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev = cur
	}
	return prev[len(b)]
}

// pluralSpoken: a phrase word is a plural form of a word shared by all candidates' names
// («облака» for «Облако левое», «Облако правое»…), so the user means all of them.
func pluralSpoken(words []string, cands []VoiceNode) bool {
	for _, w := range words {
		r := []rune(w)
		if len(r) < 4 || !strings.ContainsRune("ыиая", r[len(r)-1]) {
			continue
		}
		st, all := stem(w), true
		for _, c := range cands {
			exact, has := false, false
			for _, nw := range strings.Fields(normPhrase(c.Name + " " + c.Alias)) {
				if nw == w {
					exact = true
				}
				if stem(nw) == st {
					has = true
				}
			}
			if exact || !has {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// parseList: «включи лампы Александр и Антон», «выключи Икром, Антон и зеркало» — several devices
// in one command. Each part is parsed with the verb of the first one; all parts must name devices,
// otherwise the phrase is parsed as a whole («включи и кром» is one split name).
func parseList(t string, nodes []VoiceNode) (VoiceIntent, bool) {
	var parts []string
	for _, p := range strings.Split(" "+t+" ", " и ") {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) < 2 {
		return VoiceIntent{}, false
	}
	first := ParseVoice(parts[0], nodes, nil)
	if !controlActions[first.Action] || len(first.Targets) == 0 || len(first.Ambiguous) > 0 {
		return VoiceIntent{}, false
	}
	verb := ""
	for _, w := range strings.Fields(parts[0]) {
		if verbAction(w) != "" {
			verb = w
			break
		}
	}
	if verb == "" {
		return VoiceIntent{}, false
	}
	out := first
	out.Text = t
	seen := map[string]bool{}
	for _, id := range first.Targets {
		seen[id] = true
	}
	for _, p := range parts[1:] {
		q := p
		if verbAction(strings.Fields(p)[0]) == "" {
			q = verb + " " + p
		}
		sub := ParseVoice(q, nodes, nil)
		if sub.Action != first.Action || len(sub.Targets) == 0 || len(sub.Ambiguous) > 0 {
			return VoiceIntent{}, false
		}
		for _, id := range sub.Targets {
			if !seen[id] {
				seen[id] = true
				out.Targets = append(out.Targets, id)
			}
		}
		if sub.Unsure {
			out.Unsure = true
		}
	}
	out.Segment, out.All = "", len(out.Targets) > 1
	return out, true
}

var controlActions = map[string]bool{"on": true, "off": true, "open": true, "close": true, "stop": true}

func verbAction(w string) string {
	switch {
	case hasPrefixAny(w, "включ", "зажг", "запуст"):
		return "on"
	case hasPrefixAny(w, "выключ", "отключ", "погас", "потуш"):
		return "off"
	case hasPrefixAny(w, "откр", "подним"):
		return "open"
	case hasPrefixAny(w, "закр", "опуст"):
		return "close"
	case hasPrefixAny(w, "останов", "стоп"):
		return "stop"
	}
	return ""
}

func hasCurtainWord(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "штор") || strings.Contains(s, "жалюз") || strings.Contains(s, "портьер") || strings.Contains(s, "рулон")
}
