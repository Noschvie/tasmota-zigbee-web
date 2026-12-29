// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package knx

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// pageSize keeps an answer well below maxAnswer; the gateway allows 1000.
	pageSize = 500
	maxPages = 200
	// listLife is how long the list of datapoints is used before the gateway
	// is asked again.
	listLife  = time.Minute
	listLimit = 20 * time.Second
)

// Use is what a group address is needed for.
type Use int

// Uses of a group address.
const (
	ForSwitch     Use = iota // DPT 1
	ForBrightness            // DPT 5.001
	ForDimming               // DPT 3.007
)

// Datapoint is a group address of the ETS project.
type Datapoint struct {
	Address, Title string
	Type           string // like "1.001", or as the gateway names it; "" if unknown
}

// Suits tells if the data type fits. Nothing is said against a type that is
// missing or has an unknown name.
func (d Datapoint) Suits(use Use) bool { return suits(d.Type, use) }

func suits(dpt string, use Use) bool {
	number, sub, ok := parseType(dpt)
	switch {
	case !ok:
		return true
	case use == ForBrightness:
		return number == 5 && sub <= 1
	case use == ForDimming: // 3.008 has the same format, but moves blinds
		return number == 3 && (sub == 0 || sub == 7)
	default:
		return number == 1
	}
}

var dptRe = regexp.MustCompile(`^(?:DPS?T-)?(\d+)(?:[.-](\d+))?$`)

// parseType reads a data type: "1.001", "DPST-1-1" or a name like "switch".
func parseType(dpt string) (number, sub int, ok bool) {
	match := dptRe.FindStringSubmatch(cmp.Or(typeNames[strings.ToLower(dpt)], dpt))
	if match == nil {
		return 0, 0, false
	}
	number, _ = strconv.Atoi(match[1])
	sub, _ = strconv.Atoi(match[2])
	return number, sub, true
}

// typeText returns a data type the way people know it from ETS.
func typeText(dpt string) string {
	number, sub, ok := parseType(dpt)
	switch {
	case !ok:
		return dpt
	case sub == 0:
		return strconv.Itoa(number)
	default:
		return fmt.Sprintf("%d.%03d", number, sub)
	}
}

// typeNames are the names of data types in a semantic export of ETS, in lower
// case, as the gateway reads them (its src/utils/dpt-map.js).
var typeNames = map[string]string{
	"boolean": "1.001", "bool": "1.001", "switch": "1.001", "enable": "1.003", "ramp": "1.004", "alarm": "1.005",
	"binaryvalue": "1.006", "step": "1.007", "updown": "1.008", "openclose": "1.009", "start": "1.010", "state": "1.011",
	"invert": "1.012", "dimmsendstyle": "1.013", "inputsource": "1.014", "reset": "1.015", "ack": "1.016",
	"trigger": "1.017", "occupancy": "1.018", "windowdoor": "1.019", "logicalfunction": "1.021", "sceneab": "1.022",
	"shutter": "1.023",
	"dimming": "3.007", "blinds": "3.008",
	"percent": "5.001", "scaling": "5.001", "angle": "5.003", "tariff": "5.006", "counter8": "5.010", "value1ucount": "5.010",
	"percentv8": "6.001", "counter8s": "6.010", "value1count": "6.010",
	"counter16": "7.001", "value2ucount": "7.001", "timeperiodms": "7.002", "timeperiodsec": "7.003",
	"timeperiodmin": "7.004", "timeperiodhrs": "7.005", "propdatatype": "7.010",
	"value2count": "8.001", "deltatime100ms": "8.002", "deltatimesec": "8.003", "deltatimemin": "8.004", "deltatimehrs": "8.005",
	"temperature": "9.001", "valuetemp": "9.001", "temperaturediff": "9.002", "kelvin": "9.003", "lux": "9.004",
	"valuelux": "9.004", "speed": "9.005", "valuewind": "9.005", "valuewsp": "9.005", "pressure": "9.006", "valueangl": "9.006",
	"humidity": "9.007", "valuehumidity": "9.007", "airquality": "9.008", "valueairquality": "9.008", "valueppm": "9.008",
	"voltage": "9.020", "valuevolt": "9.020", "current": "9.021", "valuecurr": "9.021", "power": "9.024", "valuepower": "9.024",
	"valuetempf": "9.027",
	"timeofday":  "10.001", "date": "11.001", "counter32": "12.001", "value4ucount": "12.001",
	"counter32s": "13.001", "value4count": "13.001",
	"float4": "14.005", "electriccurrent": "14.019", "electricpotential": "14.027", "frequency": "14.033", "power14": "14.056",
	"string": "16.001", "stringlatin": "16.000", "scene": "17.001", "scenecontrol": "18.001", "datetime": "19.001",
	"hvacmode": "20.102",
}

// datapoints returns all group addresses of the gateway in their order.
func (c *client) datapoints(ctx context.Context) ([]Datapoint, error) {
	found := map[string]Datapoint{}
	for page, read := 0, 0; page < maxPages; page++ {
		var answer struct {
			Meta struct {
				Collection struct {
					Total int `json:"total"`
				} `json:"collection"`
			} `json:"meta"`
			Data []datapoint `json:"data"`
		}
		query := url.Values{"page[number]": {strconv.Itoa(page)}, "page[size]": {strconv.Itoa(pageSize)}}
		if err := c.api(ctx, http.MethodGet, "datapoints", query, scopeRead, nil, &answer); err != nil {
			return nil, err
		}
		for _, point := range answer.Data {
			// Addresses that cannot be entered are of no use here.
			address, err := parseAddress(point.Meta.GA)
			if err != nil || address == "" {
				continue
			}
			if _, twice := found[address]; twice {
				continue
			}
			found[address] = Datapoint{Address: address, Title: point.Attributes.Title, Type: typeText(point.Meta.DPT)}
		}
		read += len(answer.Data)
		if len(answer.Data) == 0 || read >= answer.Meta.Collection.Total {
			break
		}
	}
	list := make([]Datapoint, 0, len(found))
	for _, point := range found {
		list = append(list, point)
	}
	slices.SortFunc(list, func(a, b Datapoint) int { return slices.Compare(levels(a.Address), levels(b.Address)) })
	return list, nil
}

// levels returns the numbers of a valid group address.
func levels(address string) []int {
	var numbers []int
	for part := range strings.SplitSeq(address, "/") {
		number, _ := strconv.Atoi(part)
		numbers = append(numbers, number)
	}
	return numbers
}

// Datapoints returns the group addresses of the gateway that contain every
// word of a search in their name or data type, or begin with it.
func (m *Module) Datapoints(ctx context.Context, search string) ([]Datapoint, error) {
	all, err := m.allDatapoints(ctx)
	if err != nil {
		return nil, err
	}
	words := strings.Fields(strings.ToLower(search))
	var found []Datapoint
	for _, point := range all {
		text := strings.ToLower(point.Title + " dpt " + point.Type + " dpt" + point.Type)
		if !slices.ContainsFunc(words, func(word string) bool {
			return !strings.Contains(text, word) && !strings.HasPrefix(point.Address, word)
		}) {
			found = append(found, point)
		}
	}
	return found, nil
}

// allDatapoints asks the gateway at most once a minute. The list is not
// changed afterwards.
func (m *Module) allDatapoints(ctx context.Context) ([]Datapoint, error) {
	m.listing.Lock()
	defer m.listing.Unlock()
	if m.listed != nil && time.Since(m.listedAt) < listLife {
		return m.listed, nil
	}
	// Whoever types on gives up this request, but needs the list for the next.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), listLimit)
	defer cancel()
	list, err := m.client.datapoints(ctx)
	if err != nil {
		return nil, err
	}
	m.listed, m.listedAt = list, time.Now()
	return list, nil
}
