package crm

// ColumnTenancyPolicy declares which CRM collections hold tenant data under column tenancy.
// true means tenant-scoped; false means shared across tenants. Collections not listed here are
// tenant-scoped by default in fastygo/core. The flags are host configuration and do not change
// the Entity v3 schemas.
func ColumnTenancyPolicy() map[string]bool {
	return map[string]bool{
		"contacts":   false, // shared reference directory
		"intake":     true,
		"deals":      true,
		"activities": true,
		"tasks":      true,
		"audit_log":  true,
		"tickets":    true,
		"comments":   true,
		"messages":   true,
		"requests":   true,
	}
}
