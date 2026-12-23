package aws

import (
	"fmt"
	"strings"
	"time"
)

// The settings of a function beyond its code: each one decides something, is
// kept because it describes something Nimbus has, or is refused by name.

// lambdaRefused are settings with nothing behind them here.
var lambdaRefused = map[string]string{
	"KMSKeyArn":              "Nimbus has no KMS",
	"FileSystemConfigs":      "Nimbus has no EFS",
	"CodeSigningConfigArn":   "Nimbus verifies no code signatures",
	"DurableConfig":          "durable functions are not emulated",
	"TenancyConfig":          "tenant isolation is not emulated",
	"CapacityProviderConfig": "managed instances are not emulated",
}

// lambdaVPC is what a function reports about its network. As with an EC2
// instance the subnet is real configuration and routes nothing.
type lambdaVPC struct {
	SubnetIds               []string `json:"SubnetIds"`
	SecurityGroupIds        []string `json:"SecurityGroupIds"`
	VpcId                   string   `json:"VpcId"`
	Ipv6AllowedForDualStack bool     `json:"Ipv6AllowedForDualStack"`
}

type deadLetterConfig struct {
	TargetArn string `json:"TargetArn"`
}

// applySettings puts the settings a request names on a function, or refuses
// one it cannot honour. A setting the request leaves out is not touched.
func (s *Server) applySettings(fn *lambdaFunction, req map[string]any) (restart bool, aerr *apiError) {
	bad := func(format string, args ...any) *apiError {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: fmt.Sprintf(format, args...)}
	}
	if aerr := refuseSettings(req, lambdaRefused); aerr != nil {
		return false, aerr
	}
	for name, limits := range map[string][2]int{"Timeout": {1, 900}, "MemorySize": {128, 10240}} {
		if v, given := req[name].(float64); given && (int(v) < limits[0] || int(v) > limits[1]) {
			return false, lambdaRange(name, int(v), limits[0], limits[1])
		}
	}
	if mode := str(objMap(req["TracingConfig"])["Mode"]); mode != "" && mode != "PassThrough" {
		return false, bad("Nimbus does not support TracingConfig.Mode %s: there is no X-Ray to send traces to.", mode)
	}
	if on := str(objMap(req["SnapStart"])["ApplyOn"]); on != "" && on != "None" {
		return false, bad("Nimbus does not support SnapStart.ApplyOn %s: it takes no snapshots.", on)
	}
	if size, given := objMap(req["EphemeralStorage"])["Size"].(float64); given {
		if size < 512 || size > 10240 {
			return false, lambdaRange("EphemeralStorage.Size", int(size), 512, 10240)
		}
		fn.EphemeralStorage = map[string]any{"Size": size}
	}
	if dead := objMap(req["DeadLetterConfig"]); dead != nil {
		target := str(dead["TargetArn"])
		if aerr := s.checkDestination(target, "sqs"); aerr != nil {
			return false, aerr
		}
		fn.DeadLetterConfig = nil
		if target != "" {
			fn.DeadLetterConfig = &deadLetterConfig{TargetArn: target}
		}
	}
	if vpc := objMap(req["VpcConfig"]); vpc != nil {
		if fn.VpcConfig, aerr = s.lambdaNetwork(vpc); aerr != nil {
			return false, aerr
		}
	}
	if logging := objMap(req["LoggingConfig"]); logging != nil {
		if aerr := applyLogging(fn, logging); aerr != nil {
			return false, aerr
		}
		restart = true // the runtime reads the format from its environment
	}
	return restart, nil
}

func (s *Server) lambdaNetwork(vpc map[string]any) (*lambdaVPC, *apiError) {
	out := &lambdaVPC{SubnetIds: stringList(vpc["SubnetIds"]), SecurityGroupIds: stringList(vpc["SecurityGroupIds"])}
	out.Ipv6AllowedForDualStack, _ = vpc["Ipv6AllowedForDualStack"].(bool)
	if len(out.SubnetIds) == 0 && len(out.SecurityGroupIds) == 0 {
		return nil, nil // the way to leave a VPC
	}
	if len(out.SubnetIds) == 0 || len(out.SecurityGroupIds) == 0 {
		return nil, &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "VpcConfig needs SubnetIds and SecurityGroupIds."}
	}
	for _, id := range out.SubnetIds {
		sub, err := load(s, id, &subnet{})
		if err != nil {
			return nil, &apiError{Status: 400, Code: "InvalidParameterValueException",
				Message: "The subnet ID '" + id + "' does not exist."}
		}
		if out.VpcId != "" && out.VpcId != sub.VpcID {
			return nil, &apiError{Status: 400, Code: "InvalidParameterValueException",
				Message: "The subnets are in different VPCs."}
		}
		out.VpcId = sub.VpcID
	}
	for _, id := range out.SecurityGroupIds {
		group, err := load(s, id, &securityGroup{})
		if err != nil || group.VpcID != out.VpcId {
			return nil, &apiError{Status: 400, Code: "InvalidParameterValueException",
				Message: "The security group '" + id + "' does not exist in " + out.VpcId + "."}
		}
	}
	return out, nil
}

// lambdaLevels are the log levels, least first.
var lambdaLevels = []string{"TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL"}

func applyLogging(fn *lambdaFunction, logging map[string]any) *apiError {
	next := map[string]any{"LogFormat": "Text", "LogGroup": "/aws/lambda/" + fn.FunctionName}
	if group := str(logging["LogGroup"]); group != "" {
		next["LogGroup"] = group
	}
	switch format := str(logging["LogFormat"]); format {
	case "", "Text":
		if str(logging["ApplicationLogLevel"]) != "" || str(logging["SystemLogLevel"]) != "" {
			return &apiError{Status: 400, Code: "InvalidParameterValueException",
				Message: "A log level needs LogFormat JSON."}
		}
	case "JSON":
		next["LogFormat"] = "JSON"
		next["ApplicationLogLevel"], next["SystemLogLevel"] = "INFO", "INFO"
		for _, name := range []string{"ApplicationLogLevel", "SystemLogLevel"} {
			level := str(logging[name])
			if level == "" {
				continue
			}
			known := lambdaLevels
			if name == "SystemLogLevel" {
				known = lambdaLevels[1:4]
			}
			if !strings.Contains(" "+strings.Join(known, " ")+" ", " "+level+" ") {
				return &apiError{Status: 400, Code: "InvalidParameterValueException",
					Message: fmt.Sprintf("%s is %q; it must be one of %s.", name, level, strings.Join(known, ", "))}
			}
			next[name] = level
		}
	default:
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: fmt.Sprintf("LogFormat is %q; it must be JSON or Text.", format)}
	}
	fn.LoggingConfig = next
	fn.NimbusLogGroup = str(next["LogGroup"])
	return nil
}

func (fn *lambdaFunction) logsJSON() bool { return str(fn.LoggingConfig["LogFormat"]) == "JSON" }

// platformLines are the lines Lambda itself adds around a run, in the format
// and at the level the function asks for.
func (fn *lambdaFunction) platformLines(requestID string, took time.Duration, failed string) (start, end []string) {
	ms := float64(took.Microseconds()) / 1000
	billed := took.Milliseconds() + 1
	if !fn.logsJSON() {
		return []string{fmt.Sprintf("START RequestId: %s Version: %s", requestID, fn.Version)},
			[]string{"END RequestId: " + requestID,
				fmt.Sprintf("REPORT RequestId: %s\tDuration: %.2f ms\tBilled Duration: %d ms\t"+
					"Memory Size: %d MB\tMax Memory Used: %d MB",
					requestID, ms, billed, fn.MemorySize, fn.MemorySize/4)}
	}
	if str(fn.LoggingConfig["SystemLogLevel"]) == "WARN" {
		return nil, nil // both are INFO
	}
	status := "success"
	if failed != "" {
		status = "error"
	}
	line := func(kind string, record map[string]any) []string {
		record["requestId"] = requestID
		return []string{string(jsonBytes(map[string]any{
			"time": lambdaRecordTime(time.Now()), "type": "platform." + kind, "record": record}))}
	}
	return line("start", map[string]any{"version": fn.Version}),
		line("report", map[string]any{"status": status, "metrics": map[string]any{
			"durationMs": ms, "billedDurationMs": billed, "memorySizeMB": fn.MemorySize, "maxMemoryUsedMB": fn.MemorySize / 4}})
}
