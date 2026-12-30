package authz

const (
	ResourceOrganization  = "organization"
	ActionContractRead    = "contract_read"
	ActionContractPublish = "contract_publish"
	ActionCredit          = "credit"
	ActionReverse         = "reverse"
	ActionRefund          = "refund"
	ActionBillingRead     = "billing_read"
	ActionReconcile       = "reconcile"
)

var (
	OrganizationRead            = Permission{Resource: ResourceOrganization, Action: ActionRead}
	OrganizationWrite           = Permission{Resource: ResourceOrganization, Action: ActionWrite}
	OrganizationContractRead    = Permission{Resource: ResourceOrganization, Action: ActionContractRead}
	OrganizationContractPublish = Permission{Resource: ResourceOrganization, Action: ActionContractPublish}
	OrganizationCredit          = Permission{Resource: ResourceOrganization, Action: ActionCredit}
	OrganizationReverse         = Permission{Resource: ResourceOrganization, Action: ActionReverse}
	OrganizationRefund          = Permission{Resource: ResourceOrganization, Action: ActionRefund}
	OrganizationLogs            = Permission{Resource: ResourceOrganization, Action: ActionLogs}
	OrganizationBillingRead     = Permission{Resource: ResourceOrganization, Action: ActionBillingRead}
	OrganizationReconcile       = Permission{Resource: ResourceOrganization, Action: ActionReconcile}
)

// No implicit admin baseline. Grant organization access separately from
// managing personal accounts. HTTP operations require a browser session.
func init() {
	RegisterResource(ResourceDefinition{
		Resource: ResourceOrganization, LabelKey: "Organizations",
		Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View", DescriptionKey: "View organization sites, users, and service status."},
			{Action: ActionWrite, LabelKey: "Edit", DescriptionKey: "Open organizations, appoint administrators, and suspend or resume service."},
			{Action: ActionContractRead, LabelKey: "View contracts", DescriptionKey: "View and preview organization contract prices."},
			{Action: ActionContractPublish, LabelKey: "Publish contracts", DescriptionKey: "Publish organization contracts and price changes."},
			{Action: ActionCredit, LabelKey: "Credit organization wallets", DescriptionKey: "Add funds using a unique business reference."},
			{Action: ActionReverse, LabelKey: "Reverse credits", DescriptionKey: "Reverse a previous organization credit."},
			{Action: ActionRefund, LabelKey: "Refund usage", DescriptionKey: "Refund a previous organization charge."},
			{Action: ActionLogs, LabelKey: "Organization request logs", DescriptionKey: "Read and export request logs across all organizations."},
			{Action: ActionBillingRead, LabelKey: "View organization billing", DescriptionKey: "Read and export organization charges and ledger entries."},
			{Action: ActionReconcile, LabelKey: "Reconcile balances", DescriptionKey: "Reconcile organization opening and closing balances."},
		},
	})
}
