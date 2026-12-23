package azure

// The built-in roles for messaging: Event Grid, Service Bus, Event Hubs and
// Relay, and the one a topic's identity needs to deliver to a storage queue.
// Transcribed from Microsoft's role pages (built-in-roles/integration.md,
// analytics.md and storage.md, azure-docs commit 2fb52f07, read 2026-12-23).
//
// azure-eventgrid's README also names "Event Grid Data Receiver" and "Event
// Grid Data Contributor". Neither is on those pages, so neither is here: a
// definition nobody published would be a guess about who may read events.
// With --enforce-iam a namespace's events are received with its key, or by
// the unrestricted identity.
var messagingRoles = []builtInRole{
	{"26e0b698-aa6d-4085-9386-aadae190014d", "Azure Relay Listener",
		"Allows for listen access to Azure Relay resources.",
		[]string{
			"Microsoft.Relay/*/wcfRelays/read",
			"Microsoft.Relay/*/hybridConnections/read",
		},
		[]string{
			"Microsoft.Relay/*/listen/action",
		}},
	{"2787bf04-f1f5-4bfe-8383-c8a24483ee38", "Azure Relay Owner",
		"Allows for full access to Azure Relay resources.",
		[]string{
			"Microsoft.Relay/*",
		},
		[]string{
			"Microsoft.Relay/*",
		}},
	{"26baccc8-eea7-41f1-98f4-1762cc7f685d", "Azure Relay Sender",
		"Allows for send access to Azure Relay resources.",
		[]string{
			"Microsoft.Relay/*/wcfRelays/read",
			"Microsoft.Relay/*/hybridConnections/read",
		},
		[]string{
			"Microsoft.Relay/*/send/action",
		}},
	{"090c5cfd-751d-490a-894a-3ce6f1109419", "Azure Service Bus Data Owner",
		"Allows for full access to Azure Service Bus resources.",
		[]string{
			"Microsoft.ServiceBus/*",
		},
		[]string{
			"Microsoft.ServiceBus/*",
		}},
	{"4f6d3b9b-027b-4f4c-9142-0e5a2a2247e0", "Azure Service Bus Data Receiver",
		"Allows for receive access to Azure Service Bus resources.",
		[]string{
			"Microsoft.ServiceBus/*/queues/read",
			"Microsoft.ServiceBus/*/topics/read",
			"Microsoft.ServiceBus/*/topics/subscriptions/read",
		},
		[]string{
			"Microsoft.ServiceBus/*/receive/action",
		}},
	{"69a216fc-b8fb-44d8-bc22-1f3c2cd27a39", "Azure Service Bus Data Sender",
		"Allows for send access to Azure Service Bus resources.",
		[]string{
			"Microsoft.ServiceBus/*/queues/read",
			"Microsoft.ServiceBus/*/topics/read",
			"Microsoft.ServiceBus/*/topics/subscriptions/read",
		},
		[]string{
			"Microsoft.ServiceBus/*/send/action",
		}},
	{"1e241071-0855-49ea-94dc-649edcd759de", "EventGrid Contributor",
		"Lets you manage EventGrid operations.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.EventGrid/*",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/deployments/*",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.Support/*",
		},
		nil},
	{"428e0ff0-5e57-4d9c-a221-2c70d0e0a443", "EventGrid EventSubscription Contributor",
		"Lets you manage EventGrid event subscription operations.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.EventGrid/eventSubscriptions/*",
			"Microsoft.EventGrid/topicTypes/eventSubscriptions/read",
			"Microsoft.EventGrid/locations/eventSubscriptions/read",
			"Microsoft.EventGrid/locations/topicTypes/eventSubscriptions/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/deployments/*",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
			"Microsoft.Support/*",
		},
		nil},
	{"2414bbcf-6497-4faf-8c65-045460748405", "EventGrid EventSubscription Reader",
		"Lets you read EventGrid event subscriptions.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.EventGrid/eventSubscriptions/read",
			"Microsoft.EventGrid/topicTypes/eventSubscriptions/read",
			"Microsoft.EventGrid/locations/eventSubscriptions/read",
			"Microsoft.EventGrid/locations/topicTypes/eventSubscriptions/read",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
		},
		nil},
	{"a12b0b94-b317-4dcd-84a8-502ce99884c6", "EventGrid TopicSpaces Publisher",
		"Lets you publish messages on topicspaces.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.EventGrid/*/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/deployments/read",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
		},
		[]string{
			"Microsoft.EventGrid/topicSpaces/publish/action",
		}},
	{"4b0f2fd7-60b4-4eca-896f-4435034f8bf5", "EventGrid TopicSpaces Subscriber",
		"Lets you subscribe messages on topicspaces.",
		[]string{
			"Microsoft.Authorization/*/read",
			"Microsoft.EventGrid/*/read",
			"Microsoft.Insights/alertRules/*",
			"Microsoft.Resources/deployments/read",
			"Microsoft.Resources/subscriptions/resourceGroups/read",
		},
		[]string{
			"Microsoft.EventGrid/topicSpaces/subscribe/action",
		}},
	{"f526a384-b230-433a-b45c-95f59c4a2dec", "Azure Event Hubs Data Owner",
		"Allows for full access to Azure Event Hubs resources.",
		[]string{
			"Microsoft.EventHub/*",
		},
		[]string{
			"Microsoft.EventHub/*",
		}},
	{"a638d3c7-ab3a-418d-83e6-5f17a39d4fde", "Azure Event Hubs Data Receiver",
		"Allows receive access to Azure Event Hubs resources.",
		[]string{
			"Microsoft.EventHub/*/eventhubs/consumergroups/read",
		},
		[]string{
			"Microsoft.EventHub/*/receive/action",
		}},
	{"2b629674-e913-4c01-ae53-ef4638d8f975", "Azure Event Hubs Data Sender",
		"Allows send access to Azure Event Hubs resources.",
		[]string{
			"Microsoft.EventHub/*/eventhubs/read",
		},
		[]string{
			"Microsoft.EventHub/*/send/action",
		}},
	{"c6a89b2d-59bc-44d0-9896-0f6e12d7b80a", "Storage Queue Data Message Sender",
		"Allows for sending of Azure Storage queue messages",
		nil,
		[]string{
			"Microsoft.Storage/storageAccounts/queueServices/queues/messages/add/action",
		}},
}
