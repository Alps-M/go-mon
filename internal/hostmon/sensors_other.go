//go:build !linux

package hostmon

// 非 Linux 平台暂不提供温度采集（Windows: 无统一传感器接口；macOS: 需 SMC 特权）。

// sensorReading 是一次温度读数的中间结构。
type sensorReading struct {
	name    string
	celsius float64
}

// readSensors 返回空切片（平台不支持）。
func readSensors() []sensorReading { return nil }
