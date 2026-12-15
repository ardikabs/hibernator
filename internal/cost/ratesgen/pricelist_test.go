/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package ratesgen

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ardikabs/hibernator/internal/cost"
)

func openTestdata(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// ec2Row renders one EC2 product; every filter attribute is a parameter so a
// test can flip exactly one of them.
func ec2Row(sku, family, osName, tenancy, preSW, capacity, operation, license, instanceType string) string {
	return fmt.Sprintf(`"%s":{"sku":"%s","productFamily":"%s","attributes":{"instanceType":"%s","operatingSystem":"%s","tenancy":"%s","preInstalledSw":"%s","capacitystatus":"%s","operation":"%s","licenseModel":"%s"}}`,
		sku, sku, family, instanceType, osName, tenancy, preSW, capacity, operation, license)
}

func ec2Linux(sku, instanceType string) string {
	return ec2Row(sku, "Compute Instance", "Linux", "Shared", "NA", "Used", "RunInstances", "No License required", instanceType)
}

func priceTerm(sku, unit, price string) string {
	return fmt.Sprintf(`"%s":{"%s.T":{"offerTermCode":"T","sku":"%s","priceDimensions":{"%s.T.D":{"rateCode":"%s.T.D","unit":"%s","pricePerUnit":{"USD":"%s"}}}}}`,
		sku, sku, sku, sku, sku, unit, price)
}

func listDoc(offer, products, onDemand string) string {
	return fmt.Sprintf(`{"formatVersion":"v1.0","offerCode":"%s","version":"20261214000000","publicationDate":"2026-12-14T00:00:00Z","products":{%s},"terms":{"OnDemand":{%s},"Reserved":{}}}`,
		offer, products, onDemand)
}

func ec2Doc(products, onDemand string) string { return listDoc("AmazonEC2", products, onDemand) }

func TestParseEC2_PicksOnlyFilteredRows(t *testing.T) {
	got, src, err := ParseEC2PriceList(openTestdata(t, "ec2-excerpt.json"))
	if err != nil {
		t.Fatalf("ParseEC2PriceList: %v", err)
	}

	want := VariantRates{
		"os=linux":   {"m5.large": 0.096},
		"os=windows": {"m5.large": 0.188},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rates = %v, want %v", got, want)
	}

	wantSrc := cost.SourceEntry{Offer: "AmazonEC2", Version: "20261214215958", PublishedAt: "2026-12-14T21:59:58Z"}
	if src != wantSrc {
		t.Errorf("source = %+v, want %+v", src, wantSrc)
	}
}

func TestParseEC2_IgnoresZeroPrice(t *testing.T) {
	doc := ec2Doc(
		ec2Linux("A", "m5.large")+","+ec2Linux("B", "m5.xlarge"),
		priceTerm("A", "Hrs", "0.0000000000")+","+priceTerm("B", "Hrs", "0.1920000000"),
	)

	got, _, err := ParseEC2PriceList(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("ParseEC2PriceList: %v", err)
	}
	want := VariantRates{"os=linux": {"m5.xlarge": 0.192}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rates = %v, want %v", got, want)
	}
}

func TestParseEC2_ConflictingDuplicateErrors(t *testing.T) {
	doc := ec2Doc(
		ec2Linux("FIRST", "m5.large")+","+ec2Linux("SECOND", "m5.large"),
		priceTerm("FIRST", "Hrs", "0.0960000000")+","+priceTerm("SECOND", "Hrs", "0.1000000000"),
	)

	_, _, err := ParseEC2PriceList(strings.NewReader(doc))
	if err == nil {
		t.Fatal("expected conflict error")
	}
	if !strings.Contains(err.Error(), "FIRST") && !strings.Contains(err.Error(), "SECOND") {
		t.Errorf("error should name a conflicting SKU, got %v", err)
	}
}

func TestParseEC2_IdenticalDuplicateAccepted(t *testing.T) {
	doc := ec2Doc(
		ec2Linux("FIRST", "m5.large")+","+ec2Linux("SECOND", "m5.large"),
		priceTerm("FIRST", "Hrs", "0.0960000000")+","+priceTerm("SECOND", "Hrs", "0.0960000000"),
	)

	got, _, err := ParseEC2PriceList(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("ParseEC2PriceList: %v", err)
	}
	want := VariantRates{"os=linux": {"m5.large": 0.096}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rates = %v, want %v", got, want)
	}
}

func TestParseEC2_WindowsVariantsOfBaseRowExcluded(t *testing.T) {
	// BYOL and infrastructure-license Windows rows carry RunInstances:* operations
	// distinct from the plain Windows row and would otherwise collide with it.
	doc := ec2Doc(
		ec2Row("BASE", "Compute Instance", "Windows", "Shared", "NA", "Used", "RunInstances:0002", "No License required", "m5.large")+","+
			ec2Row("BYOL", "Compute Instance", "Windows", "Shared", "NA", "Used", "RunInstances:0800", "Bring your own license", "m5.large")+","+
			ec2Row("BOX", "Compute Instance", "Windows", "Shared", "NA", "Used", "RunInstances:0002:box", "License Included - Infrastructure", "m5.large"),
		priceTerm("BASE", "Hrs", "0.1880000000")+","+priceTerm("BYOL", "Hrs", "0.0960000000")+","+priceTerm("BOX", "Hrs", "0.5000000000"),
	)

	got, _, err := ParseEC2PriceList(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("ParseEC2PriceList: %v", err)
	}
	want := VariantRates{"os=windows": {"m5.large": 0.188}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rates = %v, want %v", got, want)
	}
}

func TestParseEC2_MissingInstanceTypeErrors(t *testing.T) {
	doc := ec2Doc(
		ec2Linux("NOTYPE", ""),
		priceTerm("NOTYPE", "Hrs", "0.0960000000"),
	)

	_, _, err := ParseEC2PriceList(strings.NewReader(doc))
	if err == nil || !strings.Contains(err.Error(), "NOTYPE") {
		t.Fatalf("expected error naming NOTYPE, got %v", err)
	}
}

func TestParse_RejectsAmbiguousPriceDimensions(t *testing.T) {
	two := `"X":{"X.T":{"offerTermCode":"T","sku":"X","priceDimensions":{` +
		`"X.T.A":{"unit":"Hrs","pricePerUnit":{"USD":"0.1"}},"X.T.B":{"unit":"Hrs","pricePerUnit":{"USD":"0.2"}}}}}`
	twoTerms := `"X":{"X.T1":{"offerTermCode":"T1","sku":"X","priceDimensions":{"X.T1.A":{"unit":"Hrs","pricePerUnit":{"USD":"0.1"}}}},` +
		`"X.T2":{"offerTermCode":"T2","sku":"X","priceDimensions":{"X.T2.A":{"unit":"Hrs","pricePerUnit":{"USD":"0.1"}}}}}`

	for name, terms := range map[string]string{"two dimensions": two, "two terms": twoTerms} {
		t.Run(name, func(t *testing.T) {
			_, _, err := ParseEC2PriceList(strings.NewReader(ec2Doc(ec2Linux("X", "m5.large"), terms)))
			if err == nil || !strings.Contains(err.Error(), "X") {
				t.Fatalf("expected error naming SKU X, got %v", err)
			}
		})
	}
}

func TestParse_RejectsNonHourlyOrNonUSDPrice(t *testing.T) {
	nonHourly := priceTerm("X", "Quantity", "0.1")
	nonUSD := `"X":{"X.T":{"offerTermCode":"T","sku":"X","priceDimensions":{"X.T.A":{"unit":"Hrs","pricePerUnit":{"CNY":"0.1"}}}}}`

	for name, terms := range map[string]string{"non-hourly unit": nonHourly, "no USD": nonUSD} {
		t.Run(name, func(t *testing.T) {
			_, _, err := ParseEC2PriceList(strings.NewReader(ec2Doc(ec2Linux("X", "m5.large"), terms)))
			if err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestParse_OfferCodeMismatchErrors(t *testing.T) {
	doc := listDoc("AmazonRDS", ec2Linux("A", "m5.large"), priceTerm("A", "Hrs", "0.096"))
	if _, _, err := ParseEC2PriceList(strings.NewReader(doc)); err == nil {
		t.Fatal("expected offerCode mismatch error")
	}
}

func TestParse_TermsBeforeProductsErrors(t *testing.T) {
	// Streaming only works when products precede terms; reordering must fail
	// loudly instead of producing an empty card.
	doc := `{"offerCode":"AmazonEC2","version":"1","publicationDate":"2026-12-14T00:00:00Z",` +
		`"terms":{"OnDemand":{` + priceTerm("A", "Hrs", "0.096") + `}},"products":{` + ec2Linux("A", "m5.large") + `}}`
	if _, _, err := ParseEC2PriceList(strings.NewReader(doc)); err == nil {
		t.Fatal("expected ordering error")
	}
}

func TestParse_MissingVersionErrors(t *testing.T) {
	doc := `{"offerCode":"AmazonEC2","products":{},"terms":{"OnDemand":{}}}`
	if _, _, err := ParseEC2PriceList(strings.NewReader(doc)); err == nil {
		t.Fatal("expected missing version error")
	}
}

func TestParse_TruncatedInputErrors(t *testing.T) {
	full, err := os.ReadFile("testdata/ec2-excerpt.json")
	if err != nil {
		t.Fatal(err)
	}
	rdsFull, err := os.ReadFile("testdata/rds-excerpt.json")
	if err != nil {
		t.Fatal(err)
	}
	engines := []EngineMapping{{APIEngine: "mysql", DatabaseEngine: "MySQL", LicenseModel: "No license required"}}

	for _, frac := range []int{10, 50, 90, 99} {
		cut := len(full) * frac / 100
		if _, _, err := ParseEC2PriceList(strings.NewReader(string(full[:cut]))); err == nil {
			t.Errorf("EC2 truncated at %d%%: expected error", frac)
		}
		rcut := len(rdsFull) * frac / 100
		if _, _, err := ParseRDSPriceList(strings.NewReader(string(rdsFull[:rcut])), engines); err == nil {
			t.Errorf("RDS truncated at %d%%: expected error", frac)
		}
	}
	if _, _, err := ParseEC2PriceList(strings.NewReader("")); err == nil {
		t.Error("empty input: expected error")
	}
}

func TestParseRDS_EngineAndDeployment(t *testing.T) {
	engines := []EngineMapping{
		{APIEngine: "mysql", DatabaseEngine: "MySQL", LicenseModel: "No license required"},
		{APIEngine: "postgres", DatabaseEngine: "PostgreSQL", LicenseModel: "No license required"},
		{APIEngine: "aurora-postgresql", DatabaseEngine: "Aurora PostgreSQL", LicenseModel: "No license required"},
	}
	got, src, err := ParseRDSPriceList(openTestdata(t, "rds-excerpt.json"), engines)
	if err != nil {
		t.Fatalf("ParseRDSPriceList: %v", err)
	}

	want := VariantRates{
		"engine=mysql,multiAZ=false":             {"db.m5.large": 0.171},
		"engine=mysql,multiAZ=true":              {"db.m5.large": 0.342},
		"engine=postgres,multiAZ=false":          {"db.m5.large": 0.178},
		"engine=postgres,multiAZ=true":           {"db.m5.large": 0.356},
		"engine=aurora-postgresql,multiAZ=false": {"db.r6g.large": 0.26},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rates = %v, want %v", got, want)
	}

	wantSrc := cost.SourceEntry{Offer: "AmazonRDS", Version: "20261214210433", PublishedAt: "2026-12-14T21:04:33Z"}
	if src != wantSrc {
		t.Errorf("source = %+v, want %+v", src, wantSrc)
	}
}

func TestParseRDS_LicenseModelSelected(t *testing.T) {
	// Oracle Standard Two is the one engine/edition in real data whose License
	// included and BYOL rows carry different prices for the same instance class.
	tests := []struct {
		license string
		want    float64
	}{
		{"License included", 0.438},
		{"Bring your own license", 0.171},
	}
	for _, tt := range tests {
		t.Run(tt.license, func(t *testing.T) {
			got, _, err := ParseRDSPriceList(openTestdata(t, "rds-excerpt.json"),
				[]EngineMapping{{APIEngine: "oracle-se2", DatabaseEngine: "Oracle", DatabaseEdition: "Standard Two", LicenseModel: tt.license}})
			if err != nil {
				t.Fatalf("ParseRDSPriceList: %v", err)
			}
			want := VariantRates{"engine=oracle-se2,multiAZ=false": {"db.m5.large": tt.want}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("rates = %v, want %v", got, want)
			}
		})
	}
}

func TestParseRDS_UnmappedEngineOmitted(t *testing.T) {
	got, _, err := ParseRDSPriceList(openTestdata(t, "rds-excerpt.json"),
		[]EngineMapping{{APIEngine: "postgres", DatabaseEngine: "PostgreSQL", LicenseModel: "No license required"}})
	if err != nil {
		t.Fatalf("ParseRDSPriceList: %v", err)
	}
	for key := range got {
		if !strings.HasPrefix(key, "engine=postgres,") {
			t.Errorf("unexpected key %q for unmapped engine", key)
		}
	}
	if len(got) != 2 {
		t.Errorf("got %d keys, want 2: %v", len(got), got)
	}
}

func TestParseRDS_NoMappingsYieldsNoRates(t *testing.T) {
	got, _, err := ParseRDSPriceList(openTestdata(t, "rds-excerpt.json"), nil)
	if err != nil {
		t.Fatalf("ParseRDSPriceList: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("got %v, want no rates", got)
	}
}

func TestParseRDS_DuplicateMappingErrors(t *testing.T) {
	_, _, err := ParseRDSPriceList(openTestdata(t, "rds-excerpt.json"), []EngineMapping{
		{APIEngine: "mysql", DatabaseEngine: "MySQL", LicenseModel: "No license required"},
		{APIEngine: "mariadb", DatabaseEngine: "MySQL", LicenseModel: "No license required"},
	})
	if err == nil {
		t.Fatal("expected duplicate mapping error")
	}
}

func rdsRow(sku, engine, license, deployment, usage string) string {
	return fmt.Sprintf(`"%s":{"sku":"%s","productFamily":"Database Instance","attributes":{"instanceType":"db.m5.large","databaseEngine":"%s","licenseModel":"%s","deploymentOption":"%s","usagetype":"%s"}}`,
		sku, sku, engine, license, deployment, usage)
}

func TestParseRDS_ExcludesCapacityReservationAndIOOptimizedUsage(t *testing.T) {
	// Real files list UnusedBox and IO-Optimized rows next to the standard
	// InstanceUsage row; IO-Optimized is priced differently and must not win.
	doc := listDoc("AmazonRDS",
		rdsRow("STD", "Aurora PostgreSQL", "No license required", "Single-AZ", "USE2-InstanceUsage:db.m5.large")+","+
			rdsRow("IO", "Aurora PostgreSQL", "No license required", "Single-AZ", "USE2-InstanceUsageIOOptimized:db.m5.large")+","+
			rdsRow("BOX", "Aurora PostgreSQL", "No license required", "Single-AZ", "USE2-UnusedBox:db.m5.large"),
		priceTerm("STD", "Hrs", "0.1000000000")+","+priceTerm("IO", "Hrs", "0.1300000000")+","+priceTerm("BOX", "Hrs", "0.2000000000"),
	)
	got, _, err := ParseRDSPriceList(strings.NewReader(doc), []EngineMapping{{APIEngine: "aurora-postgresql", DatabaseEngine: "Aurora PostgreSQL", LicenseModel: "No license required"}})
	if err != nil {
		t.Fatalf("ParseRDSPriceList: %v", err)
	}
	want := VariantRates{"engine=aurora-postgresql,multiAZ=false": {"db.m5.large": 0.1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rates = %v, want %v", got, want)
	}
}

func TestParseRDS_ConflictingDuplicateErrors(t *testing.T) {
	doc := listDoc("AmazonRDS",
		rdsRow("ONE", "MySQL", "No license required", "Single-AZ", "InstanceUsage:db.m5.large")+","+
			rdsRow("TWO", "MySQL", "No license required", "Single-AZ", "InstanceUsage:db.m5.large"),
		priceTerm("ONE", "Hrs", "0.1")+","+priceTerm("TWO", "Hrs", "0.2"),
	)
	_, _, err := ParseRDSPriceList(strings.NewReader(doc), []EngineMapping{{APIEngine: "mysql", DatabaseEngine: "MySQL", LicenseModel: "No license required"}})
	if err == nil {
		t.Fatal("expected conflict error")
	}
}

func TestParseRDS_EditionDisambiguatesSQLServer(t *testing.T) {
	engines := []EngineMapping{
		{APIEngine: "sqlserver-se", DatabaseEngine: "SQL Server", DatabaseEdition: "Standard", LicenseModel: "License included"},
		{APIEngine: "sqlserver-ee", DatabaseEngine: "SQL Server", DatabaseEdition: "Enterprise", LicenseModel: "License included"},
	}
	got, _, err := ParseRDSPriceList(openTestdata(t, "rds-excerpt.json"), engines)
	if err != nil {
		t.Fatalf("ParseRDSPriceList: %v", err)
	}

	// The excerpt also holds a Web edition row, which no mapping selects.
	want := VariantRates{
		"engine=sqlserver-se,multiAZ=false": {"db.m5.large": 0.977, "db.m5.xlarge": 1.224},
		"engine=sqlserver-ee,multiAZ=false": {"db.m5.xlarge": 2.336},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rates = %v, want %v", got, want)
	}
}

func TestParseRDS_EditionDisambiguatesOracle(t *testing.T) {
	engines := []EngineMapping{
		{APIEngine: "oracle-se2", DatabaseEngine: "Oracle", DatabaseEdition: "Standard Two", LicenseModel: "License included"},
		{APIEngine: "oracle-ee", DatabaseEngine: "Oracle", DatabaseEdition: "Enterprise", LicenseModel: "Bring your own license"},
	}
	got, _, err := ParseRDSPriceList(openTestdata(t, "rds-excerpt.json"), engines)
	if err != nil {
		t.Fatalf("ParseRDSPriceList: %v", err)
	}

	// Real Enterprise rows exist only as BYOL, so the two editions differ in license too.
	want := VariantRates{
		"engine=oracle-se2,multiAZ=false": {"db.m5.large": 0.438},
		"engine=oracle-ee,multiAZ=false":  {"db.m5.large": 0.171},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rates = %v, want %v", got, want)
	}
}

func TestParseRDS_EditionlessMappingStillConflictsAcrossEditions(t *testing.T) {
	// Without an edition the mapping spans Standard and Enterprise rows that have
	// different prices for db.m5.xlarge; that must stay a loud error.
	_, _, err := ParseRDSPriceList(openTestdata(t, "rds-excerpt.json"), []EngineMapping{
		{APIEngine: "sqlserver", DatabaseEngine: "SQL Server", LicenseModel: "License included"},
	})
	if err == nil {
		t.Fatal("expected conflict error across editions")
	}
}

func TestParseRDS_OverlappingEditionMappingsError(t *testing.T) {
	tests := map[string][]EngineMapping{
		"same edition twice": {
			{APIEngine: "a", DatabaseEngine: "SQL Server", DatabaseEdition: "Standard", LicenseModel: "License included"},
			{APIEngine: "b", DatabaseEngine: "SQL Server", DatabaseEdition: "Standard", LicenseModel: "License included"},
		},
		"editionless overlaps edition-specific": {
			{APIEngine: "a", DatabaseEngine: "SQL Server", LicenseModel: "License included"},
			{APIEngine: "b", DatabaseEngine: "SQL Server", DatabaseEdition: "Standard", LicenseModel: "License included"},
		},
	}
	for name, engines := range tests {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ParseRDSPriceList(openTestdata(t, "rds-excerpt.json"), engines); err == nil {
				t.Fatal("expected overlapping mapping error")
			}
		})
	}
}
