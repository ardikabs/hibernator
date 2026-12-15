/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import "github.com/ardikabs/hibernator/internal/cost/ratesgen"

// DefaultRDSEngines maps each RDS API engine the pricer can ask about to the
// price-list rows that price it. DatabaseEngine, DatabaseEdition and
// LicenseModel must match AWS's wording verbatim.
//
// oracle-ee is left out on purpose: its rows cannot be told apart from the
// other Oracle editions by these three attributes, and guessing would borrow
// another edition's rate. custom-* engines have no public price-list rows.
//
// A fresh slice per call so a caller editing its copy cannot change the default.
func DefaultRDSEngines() []ratesgen.EngineMapping {
	return []ratesgen.EngineMapping{
		{APIEngine: "mysql", DatabaseEngine: "MySQL", LicenseModel: "No license required"},
		{APIEngine: "postgres", DatabaseEngine: "PostgreSQL", LicenseModel: "No license required"},
		{APIEngine: "mariadb", DatabaseEngine: "MariaDB", LicenseModel: "No license required"},
		{APIEngine: "aurora-mysql", DatabaseEngine: "Aurora MySQL", LicenseModel: "No license required"},
		{APIEngine: "aurora-postgresql", DatabaseEngine: "Aurora PostgreSQL", LicenseModel: "No license required"},
		{APIEngine: "sqlserver-ex", DatabaseEngine: "SQL Server", DatabaseEdition: "Express", LicenseModel: "License included"},
		{APIEngine: "sqlserver-web", DatabaseEngine: "SQL Server", DatabaseEdition: "Web", LicenseModel: "License included"},
		{APIEngine: "sqlserver-se", DatabaseEngine: "SQL Server", DatabaseEdition: "Standard", LicenseModel: "License included"},
		{APIEngine: "sqlserver-ee", DatabaseEngine: "SQL Server", DatabaseEdition: "Enterprise", LicenseModel: "License included"},
		{APIEngine: "oracle-se2", DatabaseEngine: "Oracle", DatabaseEdition: "Standard Two", LicenseModel: "License included"},
	}
}
