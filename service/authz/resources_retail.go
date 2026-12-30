package authz

const (
	ResourceRetail     = "retail"
	ActionCustomers    = "accounts"
	ActionBillingWrite = "billing_write"
	ActionLogs         = "logs"
)

// None of the original account state grants imply the newly separated high
// risk operations. A role must explicitly acquire each one.
var (
	RetailRead         = Permission{Resource: ResourceRetail, Action: ActionRead}
	RetailState        = Permission{Resource: ResourceRetail, Action: ActionWrite}
	RetailAccounts     = Permission{Resource: ResourceRetail, Action: ActionCustomers}
	RetailBillingRead  = Permission{Resource: ResourceRetail, Action: ActionBillingRead}
	RetailBillingWrite = Permission{Resource: ResourceRetail, Action: ActionBillingWrite}
	RetailLogs         = Permission{Resource: ResourceRetail, Action: ActionLogs}
)

func init() {
	RegisterResource(ResourceDefinition{
		Resource: RetailRead.Resource, LabelKey: "Users",
		Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View", DescriptionKey: "View personal accounts and sign-in statistics."},
			{Action: ActionWrite, LabelKey: "Edit", DescriptionKey: "Disable or enable personal accounts."},
			{Action: ActionCustomers, LabelKey: "Manage personal accounts", DescriptionKey: "Create, edit and delete personal accounts and manage their sign-in methods."},
			{Action: ActionBillingRead, LabelKey: "View personal billing", DescriptionKey: "View top-ups, subscriptions, invoices and redemption codes."},
			{Action: ActionBillingWrite, LabelKey: "Manage personal billing", DescriptionKey: "Adjust balances, growth and referral rewards, and manage top-ups, subscriptions, invoices and redemption codes."},
			{Action: ActionLogs, LabelKey: "Personal usage logs", DescriptionKey: "Read personal usage statistics and task history and export request logs."},
		},
	})
}
