package main

import "syscall"

type syscallRusage syscall.Rusage

func getrusage(ru *syscallRusage) {
	syscall.Getrusage(syscall.RUSAGE_SELF, (*syscall.Rusage)(ru))
}

func (ru *syscallRusage) seconds() float64 {
	return float64(ru.Utime.Sec+ru.Stime.Sec) + float64(ru.Utime.Usec+ru.Stime.Usec)/1e6
}
