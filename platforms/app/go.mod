module vauth-app

go 1.26.5

require (
	dbvox v0.0.0-00010101000000-000000000000
	vauth v0.0.0-00010101000000-000000000000
	vwebview v0.0.0-00010101000000-000000000000
)

// свои пакеты — копиями в platforms/ (их сверяет с git.voxsel.ru build.js), протокол — из platforms/server/
replace (
	dbvox => ../dbvox
	vauth => ../server
	vwebview => ../vwebview
)
