package constants

const (
	TenantIDHeaderName    = "X-TENANT_ID"
	PartitionIDHeaderName = "X-PARTITION_ID"
	RouteIDHeaderName     = "X-ROUTE_ID"

	// RouteTenantIDHeaderName and RoutePartitionIDHeaderName name the partition that
	// owns the message's route. It differs from the notification's own partition when
	// the message leaves on another partition's route, as sign-in codes on the
	// platform's number do.
	RouteTenantIDHeaderName    = "X-ROUTE_TENANT_ID"
	RoutePartitionIDHeaderName = "X-ROUTE_PARTITION_ID"

	APIConnectionCredentialsHeaderName = "X-API_CONNECTION_CREDENTIALS"
	APIKeyHeaderName                   = "X-API_KEY"
	APISenderIDHeaderName              = "X-API_SENDER_ID"
	APIUserNameHeaderName              = "X-API_USERNAME_ID"
)
