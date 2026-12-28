package native

/*
#cgo LDFLAGS: -framework Metal -framework Foundation -framework IOKit -framework CoreFoundation
void BQReadAppleGPU(double *util, double *used, double *allocated, double *budget);
*/
import "C"

func readAppleGPU() appleCounters {
	util, used, allocated, budget := C.double(-1), C.double(-1), C.double(-1), C.double(-1)
	C.BQReadAppleGPU(&util, &used, &allocated, &budget)
	return appleCounters{float64(util), float64(used), float64(allocated), float64(budget)}
}
