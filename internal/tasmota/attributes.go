// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Attribute is an attribute of a Zigbee cluster.
type Attribute struct {
	Cluster, ID int
	// Name is what Tasmota calls the attribute in its reports.
	Name string
	// Type is the Zigbee data type.
	Type int
	// Divider converts the raw value to the reported one.
	Divider  int
	Writable bool
}

// Target is one attribute of one endpoint.
type Target struct{ Endpoint, Cluster, ID int }

// clusterGreenPower has attributes with security keys.
const clusterGreenPower = 0x0021

// Check explains why the target cannot be read or written.
func (t Target) Check() error {
	switch {
	case t.Endpoint < 1 || t.Endpoint > 240:
		return errors.New("the endpoint must be between 1 and 240")
	case t.Cluster < 0 || t.Cluster > 0xFFFF:
		return errors.New("the cluster must be a number like 0x0006")
	case t.ID < 0 || t.ID > 0xFFFF:
		return errors.New("the attribute must be a number like 0x4003")
	case t.Cluster == clusterGreenPower:
		return errors.New("the cluster Green Power contains security keys and is not available here")
	}
	return nil
}

// key is how Tasmota names an attribute it does not know.
func (t Target) key() string { return fmt.Sprintf("%04X/%04X", t.Cluster, t.ID) }

// Attribute returns what is known about the attribute.
func (t Target) Attribute() (Attribute, bool) {
	i := slices.IndexFunc(attributes, func(a Attribute) bool { return a.Cluster == t.Cluster && a.ID == t.ID })
	if i < 0 {
		return Attribute{}, false
	}
	return attributes[i], true
}

// Label is the name of the attribute, or its numbers.
func (t Target) Label() string {
	if a, ok := t.Attribute(); ok {
		return a.Name
	}
	return t.key()
}

// Find returns the value of the attribute in a report. Tasmota knows more
// attributes than this application: for one that is not in the list, any name
// that is not in it either can be the answer.
func (t Target) Find(report DeviceReport) (Value, bool) {
	attribute, known := t.Attribute()
	for _, value := range report.Values {
		if value.Endpoint != 0 && value.Endpoint != t.Endpoint {
			continue
		}
		if value.Name == t.key() || known && value.Name == attribute.Name {
			return value, true
		}
		if !known && !strings.Contains(value.Name, "/") &&
			!slices.ContainsFunc(attributes, func(a Attribute) bool { return a.Name == value.Name }) {
			return value, true
		}
	}
	return Value{}, false
}

// ClusterAttributes returns the known attributes of a cluster ("0x0006").
func ClusterAttributes(cluster string) []Attribute {
	var found []Attribute
	for _, attribute := range attributes {
		if fmt.Sprintf("0x%04X", attribute.Cluster) == cluster {
			found = append(found, attribute)
		}
	}
	return found
}

// DataType is a Zigbee data type that can be written.
type DataType struct {
	ID       int
	Name     string
	min, max float64 // of numbers
}

const (
	typeBool   = 0x10
	typeFloat  = 0x39
	typeString = 0x42
)

// DataTypes are the types Tasmota can write.
var DataTypes = []DataType{
	{typeBool, "Boolean", 0, 1},
	{0x18, "Bitmap, 8 bit", 0, math.MaxUint8},
	{0x19, "Bitmap, 16 bit", 0, math.MaxUint16},
	{0x1B, "Bitmap, 32 bit", 0, math.MaxUint32},
	{0x20, "Unsigned, 8 bit", 0, math.MaxUint8},
	{0x21, "Unsigned, 16 bit", 0, math.MaxUint16},
	{0x22, "Unsigned, 24 bit", 0, 1<<24 - 1},
	{0x23, "Unsigned, 32 bit", 0, math.MaxUint32},
	{0x28, "Signed, 8 bit", math.MinInt8, math.MaxInt8},
	{0x29, "Signed, 16 bit", math.MinInt16, math.MaxInt16},
	{0x2A, "Signed, 24 bit", -1 << 23, 1<<23 - 1},
	{0x2B, "Signed, 32 bit", math.MinInt32, math.MaxInt32},
	{0x30, "Enumeration, 8 bit", 0, math.MaxUint8},
	{0x31, "Enumeration, 16 bit", 0, math.MaxUint16},
	{typeFloat, "Floating point", -math.MaxFloat32, math.MaxFloat32},
	{typeString, "Text", 0, 0},
}

// maxStringLength is the length in bytes to which Tasmota cuts written texts.
const maxStringLength = 32

// ReadAttribute asks a device for the value of an attribute.
func ReadAttribute(short string, t Target) Command {
	return zbSendFields(map[string]any{"Device": short, "Endpoint": t.Endpoint, "Cluster": t.Cluster, "Read": t.ID})
}

// Write is a checked value for an attribute.
type Write struct {
	Target
	dataType int
	raw      any // what is sent
	// reported is the value the device should report afterwards; nil if the
	// conversion is not known.
	reported any
}

// NewWrite checks a value as typed by a user. dataType only counts for
// attributes that are not in the list; numbers of the others have the unit in
// which they are reported.
func NewWrite(t Target, dataType int, value string) (Write, error) {
	if err := t.Check(); err != nil {
		return Write{}, err
	}
	attribute, known := t.Attribute()
	divider := 1
	if known {
		if !attribute.Writable {
			return Write{}, fmt.Errorf("%s can only be read", attribute.Name)
		}
		dataType, divider = attribute.Type, attribute.Divider
	}
	i := slices.IndexFunc(DataTypes, func(d DataType) bool { return d.ID == dataType })
	if i < 0 {
		return Write{}, errors.New("choose the data type of the attribute")
	}
	w := Write{Target: t, dataType: dataType}
	if dataType == typeString {
		if len(value) > maxStringLength || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
			return Write{}, fmt.Errorf("the text must not be longer than %d characters (umlauts count twice)", maxStringLength)
		}
		w.raw = value
		if known {
			w.reported = value
		}
		return w, nil
	}
	number, err := parseInput(dataType, value)
	if err != nil {
		return Write{}, err
	}
	raw, limits := number*float64(divider), DataTypes[i]
	if dataType != typeFloat {
		if math.Abs(raw-math.Round(raw)) > 1e-6 {
			if divider == 1 {
				return Write{}, errors.New("the value must be a whole number")
			}
			return Write{}, fmt.Errorf("the value must be a multiple of %s", formatNumber(1/float64(divider)))
		}
		raw = math.Round(raw)
	}
	if raw < limits.min || raw > limits.max {
		return Write{}, fmt.Errorf("the value must be between %s and %s", formatNumber(limits.min/float64(divider)), formatNumber(limits.max/float64(divider)))
	}
	if dataType != typeFloat && float64(float32(raw)) != raw {
		return Write{}, errors.New("the bridge cannot send this number exactly") // it calculates with 32 bit floats
	}
	w.raw = raw
	if known {
		w.reported = number
	}
	return w, nil
}

func parseInput(dataType int, text string) (float64, error) {
	text = strings.TrimSpace(text)
	if dataType == typeBool {
		switch strings.ToLower(text) {
		case "1", "on", "true":
			return 1, nil
		case "0", "off", "false":
			return 0, nil
		}
		return 0, errors.New("the value must be 0 or 1")
	}
	if hex, ok := strings.CutPrefix(strings.ToLower(text), "0x"); ok {
		number, err := strconv.ParseUint(hex, 16, 32)
		if err != nil {
			return 0, errors.New("the value must be a number")
		}
		return float64(number), nil
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, errors.New("the value must be a number")
	}
	return number, nil
}

func formatNumber(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

// Command writes the value. The attribute is named by its numbers and type,
// because some names exist in several clusters; the value is the raw one then.
func (w Write) Command(short string) Command {
	return zbSendFields(map[string]any{"Device": short, "Endpoint": w.Endpoint,
		"Write": map[string]any{fmt.Sprintf("%s%%%02X", w.key(), w.dataType): w.raw}})
}

// Matches reports whether a reported value is the written one.
func (w Write) Matches(value Value) bool {
	switch want := w.reported.(type) {
	case string:
		return value.Text == want
	case float64:
		got, err := parseInput(w.dataType, value.Text)
		return err == nil && math.Abs(got-want) < 0.006 // reported with two decimals
	}
	return true
}

// Comparable reports whether Matches can tell the written value from others.
func (w Write) Comparable() bool { return w.reported != nil }

// Value is a reported value of an attribute.
type Value struct {
	Endpoint int // 0 if not reported
	Name     string
	Text     string
}

// Limits for the values of a device, which come from outside.
const (
	maxValues      = 100
	maxValueLength = 200
)

var valueName = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]{0,63}|[0-9A-F]{4}/[0-9A-F]{4})$`)

// secretNames are attributes with keys (cluster Green Power).
var secretNames = regexp.MustCompile(`(?i)key|^0021/`)

// publicKeyNames contain "key" without being one.
var publicKeyNames = []string{"ThermostatKeypadLockout"}

// valueAllowed drops commands ("0006!01"), odd names and security keys.
func valueAllowed(name, text string) bool {
	return valueName.MatchString(name) && len(text) <= maxValueLength &&
		(!secretNames.MatchString(name) || slices.Contains(publicKeyNames, name))
}

// storedValues are the values the bridge keeps and tells in ZbInfo.
var storedValues = []string{"Power", "Dimmer", "Hue", "Sat", "X", "Y", "CT", "ColorMode", "ThSetpoint", "TempTarget",
	"Illuminance", "Temperature", "Pressure", "Humidity", "Occupancy", "CO2", "ZoneType", "ZoneStatus", "RMSVoltage",
	"ActivePower", "BatteryPercentage"}

// storedValue splits the name of a value in ZbInfo: since Tasmota 16 it ends
// with the endpoint, if that is not 1 ("Power15").
func storedValue(key string, endpoints []int) (name string, endpoint int, ok bool) {
	if slices.Contains(storedValues, key) {
		if len(endpoints) > 0 && !slices.Contains(endpoints, 1) {
			return key, endpoints[0], true // older versions do not name it
		}
		return key, 1, true
	}
	for _, endpoint := range endpoints {
		if name, ok := strings.CutSuffix(key, strconv.Itoa(endpoint)); ok && slices.Contains(storedValues, name) {
			return name, endpoint, true
		}
	}
	return "", 0, false
}

// attributes are the attributes offered for reading and writing. Names, types
// and dividers are those of Tasmota 16.1, the right to write is from the
// Zigbee Cluster Library.
var attributes = []Attribute{
	{0x0000, 0x0000, "ZCLVersion", 0x20, 1, false},
	{0x0000, 0x0001, "AppVersion", 0x20, 1, false},
	{0x0000, 0x0002, "StackVersion", 0x20, 1, false},
	{0x0000, 0x0003, "HWVersion", 0x20, 1, false},
	{0x0000, 0x0004, "Manufacturer", 0x42, 1, false},
	{0x0000, 0x0005, "ModelId", 0x42, 1, false},
	{0x0000, 0x0006, "DateCode", 0x42, 1, false},
	{0x0000, 0x0007, "PowerSource", 0x30, 1, false},
	{0x0000, 0x0010, "LocationDescription", 0x42, 1, true},
	{0x0000, 0x0011, "PhysicalEnvironment", 0x30, 1, true},
	{0x0000, 0x0012, "DeviceEnabled", 0x10, 1, true},
	{0x0000, 0x4000, "SWBuildID", 0x42, 1, false},
	{0x0001, 0x0000, "MainsVoltage", 0x21, 1, false},
	{0x0001, 0x0020, "BatteryVoltage", 0x20, 10, false},
	{0x0001, 0x0021, "BatteryPercentage", 0x20, 2, false},
	{0x0002, 0x0000, "CurrentTemperature", 0x29, 1, false},
	{0x0002, 0x0001, "MinTempExperienced", 0x29, 1, false},
	{0x0002, 0x0002, "MaxTempExperienced", 0x29, 1, false},
	{0x0003, 0x0000, "IdentifyTime", 0x21, 1, true},
	{0x0006, 0x0000, "Power", 0x10, 1, false},
	{0x0006, 0x4003, "StartUpOnOff", 0x30, 1, true},
	{0x0006, 0x4001, "OnTime", 0x21, 1, true},
	{0x0006, 0x4002, "OffWaitTime", 0x21, 1, true},
	{0x0007, 0x0000, "SwitchType", 0x30, 1, false},
	{0x0007, 0x0010, "SwitchActions", 0x30, 1, true},
	{0x0008, 0x0000, "Dimmer", 0x20, 1, false},
	{0x0008, 0x0002, "DimmerMinLevel", 0x20, 1, false},
	{0x0008, 0x0003, "DimmerMaxLevel", 0x20, 1, false},
	{0x0008, 0x000F, "DimmerOptions", 0x18, 1, true},
	{0x0008, 0x0010, "OnOffTransitionTime", 0x21, 1, true},
	{0x0008, 0x0011, "OnLevel", 0x20, 1, true},
	{0x0008, 0x0012, "OnTransitionTime", 0x21, 1, true},
	{0x0008, 0x0013, "OffTransitionTime", 0x21, 1, true},
	{0x0008, 0x0014, "DefaultMoveRate", 0x21, 1, true},
	{0x0008, 0x4000, "DimmerStartUpLevel", 0x20, 1, true},
	{0x0102, 0x0000, "WindowCoveringType", 0x30, 1, false},
	{0x0102, 0x0007, "ConfigStatus", 0x18, 1, false},
	{0x0102, 0x0008, "CurrentPositionLiftPercentage", 0x20, 1, false},
	{0x0102, 0x0009, "CurrentPositionTiltPercentage", 0x20, 1, false},
	{0x0102, 0x0017, "Mode", 0x18, 1, true},
	{0x0201, 0x0000, "LocalTemperature", 0x29, 100, false},
	{0x0201, 0x0001, "OutdoorTemperature", 0x29, 100, false},
	{0x0201, 0x0007, "PICoolingDemand", 0x20, 1, false},
	{0x0201, 0x0008, "PIHeatingDemand", 0x20, 1, false},
	{0x0201, 0x0010, "LocalTemperatureCalibration", 0x28, 10, true},
	{0x0201, 0x0011, "OccupiedCoolingSetpoint", 0x29, 100, true},
	{0x0201, 0x0012, "OccupiedHeatingSetpoint", 0x29, 100, true},
	{0x0201, 0x0013, "UnoccupiedCoolingSetpoint", 0x29, 100, true},
	{0x0201, 0x0014, "UnoccupiedHeatingSetpoint", 0x29, 100, true},
	{0x0201, 0x001A, "RemoteSensing", 0x18, 1, true},
	{0x0201, 0x001B, "ControlSequenceOfOperation", 0x30, 1, true},
	{0x0201, 0x001C, "SystemMode", 0x30, 1, true},
	{0x0201, 0x001E, "ThermostatRunningMode", 0x30, 1, false},
	{0x0202, 0x0000, "FanMode", 0x30, 1, true},
	{0x0202, 0x0001, "FanModeSequence", 0x30, 1, true},
	{0x0204, 0x0000, "TemperatureDisplayMode", 0x30, 1, true},
	{0x0204, 0x0001, "ThermostatKeypadLockout", 0x30, 1, true},
	{0x0204, 0x0002, "ThermostatScheduleProgrammingVisibility", 0x30, 1, true},
	{0x0300, 0x0000, "Hue", 0x20, 1, false},
	{0x0300, 0x0001, "Sat", 0x20, 1, false},
	{0x0300, 0x0003, "X", 0x21, 1, false},
	{0x0300, 0x0004, "Y", 0x21, 1, false},
	{0x0300, 0x0007, "CT", 0x21, 1, false},
	{0x0300, 0x0008, "ColorMode", 0x30, 1, false},
	{0x0300, 0x4001, "EnhancedColorMode", 0x30, 1, false},
	{0x0300, 0x400A, "ColorCapabilities", 0x19, 1, false},
	{0x0300, 0x400B, "ColorTempPhysicalMinMireds", 0x21, 1, false},
	{0x0300, 0x400C, "ColorTempPhysicalMaxMireds", 0x21, 1, false},
	{0x0300, 0x4010, "ColorStartUpColorTempireds", 0x21, 1, true},
	{0x0301, 0x0000, "BallastPhysicalMinLevel", 0x20, 1, false},
	{0x0301, 0x0001, "BallastPhysicalMaxLevel", 0x20, 1, false},
	{0x0301, 0x0002, "BallastStatus", 0x18, 1, false},
	{0x0301, 0x0010, "BallastMinLevel", 0x20, 1, true},
	{0x0301, 0x0011, "BallastMaxLevel", 0x20, 1, true},
	{0x0301, 0x0012, "BallastPowerOnLevel", 0x20, 1, true},
	{0x0301, 0x0013, "BallastPowerOnFadeTime", 0x21, 1, true},
	{0x0301, 0x0015, "BallastFactorAdjustment", 0x20, 1, true},
	{0x0301, 0x0020, "BallastLampQuantity", 0x20, 1, false},
	{0x0301, 0x0030, "LampType", 0x42, 1, true},
	{0x0301, 0x0031, "LampManufacturer", 0x42, 1, true},
	{0x0301, 0x0032, "LampRatedHours", 0x22, 1, true},
	{0x0301, 0x0033, "LampBurnHours", 0x22, 1, true},
	{0x0301, 0x0034, "LampAlarmMode", 0x18, 1, true},
	{0x0301, 0x0035, "LampBurnHoursTripPoint", 0x22, 1, true},
	{0x0400, 0x0000, "Illuminance", 0x21, 1, false},
	{0x0400, 0x0001, "IlluminanceMinMeasuredValue", 0x21, 1, false},
	{0x0400, 0x0002, "IlluminanceMaxMeasuredValue", 0x21, 1, false},
	{0x0402, 0x0000, "Temperature", 0x29, 100, false},
	{0x0402, 0x0001, "TemperatureMinMeasuredValue", 0x29, 100, false},
	{0x0402, 0x0002, "TemperatureMaxMeasuredValue", 0x29, 100, false},
	{0x0402, 0x0003, "TemperatureTolerance", 0x21, 100, false},
	{0x0403, 0x0000, "Pressure", 0x29, 1, false},
	{0x0403, 0x0001, "PressureMinMeasuredValue", 0x29, 1, false},
	{0x0403, 0x0002, "PressureMaxMeasuredValue", 0x29, 1, false},
	{0x0405, 0x0000, "Humidity", 0x21, 100, false},
	{0x0405, 0x0001, "HumidityMinMeasuredValue", 0x21, 1, false},
	{0x0405, 0x0002, "HumidityMaxMeasuredValue", 0x21, 1, false},
	{0x0406, 0x0000, "Occupancy", 0x18, 1, false},
	{0x0406, 0x0001, "OccupancySensorType", 0x30, 1, false},
	{0x0406, 0x0010, "PIROccupiedToUnoccupiedDelay", 0x21, 1, true},
	{0x0406, 0x0011, "PIRUnoccupiedToOccupiedDelay", 0x21, 1, true},
	{0x0406, 0x0012, "PIRUnoccupiedToOccupiedThreshold", 0x20, 1, true},
	{0x040D, 0x0000, "CO2", 0x39, 1, false},
	{0x0500, 0x0000, "ZoneState", 0x30, 1, false},
	{0x0500, 0x0001, "ZoneType", 0x31, 1, false},
	{0x0500, 0x0002, "ZoneStatus", 0x19, 1, false},
	{0x0702, 0x0000, "CurrentSummationDelivered", 0x25, 1, false},
	{0x0702, 0x0001, "CurrentSummationReceived", 0x25, 1, false},
	{0x0B04, 0x0300, "ACFrequency", 0x21, 1, false},
	{0x0B04, 0x0505, "RMSVoltage", 0x21, 1, false},
	{0x0B04, 0x0508, "RMSCurrent", 0x21, 1, false},
	{0x0B04, 0x050B, "ActivePower", 0x29, 1, false},
	{0x0B04, 0x050E, "ReactivePower", 0x29, 1, false},
	{0x0B04, 0x050F, "ApparentPower", 0x29, 1, false},
	{0x0B04, 0x0510, "PowerFactor", 0x28, 1, false},
}
