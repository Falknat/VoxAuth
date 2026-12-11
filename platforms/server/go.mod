module vauth

go 1.26.5

require dbvox v0.0.0-00010101000000-000000000000

// база — копией в platforms/ (её сверяет с git.voxsel.ru build.js)
replace dbvox => ../dbvox
