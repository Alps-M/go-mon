//go:build linux

package hostmon

import (
	"context"

	"github.com/shirou/gopsutil/v4/sensors"
)

// sensorReading 是一次温度读数的中间结构。
type sensorReading struct {
	name    string
	celsius float64
}

// readSensors 读取全部 hwmon 传感器温度并按传感器名聚合（同名取平均）。
// 失败或无传感器时返回空（不产生样本）。
func readSensors() []sensorReading {
	stats, err := sensors.TemperaturesWithContext(context.Background())
	if err != nil || len(stats) == 0 {
		return nil
	}
	agg := map[string][2]float64{} // name → [sum, count]
	for _, st := range stats {
		if st.Temperature <= 0 || st.Temperature > 150 {
			continue // 异常读数（-host 桩值）
		}
		name := st.SensorKey
		if name == "" {
			continue
		}
		cur := agg[name]
		cur[0] += st.Temperature
		cur[1]++
		agg[name] = cur
	}
	out := make([]sensorReading, 0, len(agg))
	for name, v := range agg {
		if v[1] > 0 {
			out = append(out, sensorReading{name: name, celsius: v[0] / v[1]})
		}
	}
	return out
}
