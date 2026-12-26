# Constantinople: which building stands for which resource

**Approved by Bryan on 2026-12-25 and built the same day**, with two changes: the landmarks
of the two other cities had to have a known form, and parish churches had to look nothing like
Hagia Sophia. What each building looks like is in [the catalogue](CONSTANTINOPLE-CATALOGUE.md).
`test/ui/map-mapping.test.js` reads this document and checks that the code gives every type
the building that is written here.

## In numbers

| | Types | Land (city, walls, district, quarter) | Building stays | New or other building |
|---|---|---|---|---|
| Azure | 123 | 4 | 57 | 62 |
| AWS | 31 | 3 | 14 | 14 |
| Google Cloud | 23 | 3 | 9 | 11 |
| Kubernetes, in all three clouds | 5 | 0 | 3 | 2 |
| **All** | **182** | **10** | **83** | **89** |

These are the types that Nimbus has a badge for, and replica sets, which it mirrors
without one. 16 more Azure types have a building although Nimbus only stores what
it is sent; they are listed after Azure. Any other type gets the plain house.

85 kinds of building in all: 35 stay as they are, 5 get another form, 45 are new.
Before there were 44.

## Rules

- A building is chosen for what it **did**, not for how it looked.
- Real landmarks stand once. What a resource gets is always a kind that can be built
  many times.
- The ring of light, the real name, the badge and the inspector do not change. A
  Greek name never stands alone.
- Nothing moves as if it carried data unless Nimbus recorded the event.
- What history does not answer is marked as inferred or invented.

## The Hippodrome for functions

Bryan's idea, and it holds. A race day had about 24 races, each of seven laps, with up
to eight chariots at once, and between races the track was empty. That is a function: it
waits, starts on a signal, runs to its end, and many can run side by side.

It also explains the rest of Lambda better than anything I found. The starting gates are
the event source mapping, the stone monuments of the charioteer Porphyrius are the
published versions, which never change, and **the Blues and the Greens are the alias**,
which shares traffic between two versions.

One change to the idea: there is one Hippodrome and there may be fifty functions. So each
function gets a small racecourse of its own, and the great Hippodrome stays scenery, as
now. Azure function apps get it too: Nimbus tells them from web apps by the field `kind`.

## What stands for a city

| City | Before | Now |
|---|---|---|
| Azure, the capital | Hagia Sophia | Hagia Sophia |
| AWS, the trading port | nothing | **Ὡρεῖον τῆς Τενέδου**, Justinian's granary on Tenedos, where the grain fleet unloaded. Procopius gives its length, breadth and "very great height" |
| Google Cloud, the city of scholars | nothing | **Βασίλειος Στοά**, the great court with a stoa on each side where the schools, the library and the law courts were. Procopius describes it |

First proposed were the Horrea Alexandrina and the Capitol. Their form is not known, and
nothing is to be invented and shown as real. What is not known of the two that were built is
written in the catalogue: the heights and the roofs of both, and the granary's front, which
follows the one that still stands at Patara.

Scenery: the Great Palace, the forums, the great aqueduct, the great cistern, the harbours,
and since then parish churches and public baths, which stand for no resource any longer. The
great Baths of Zeuxippus are left out, because their form is not known.

**Looked for again on 2026-12-25, and not found.** None of the three was built.

| | What was read | What is missing |
|---|---|---|
| The Capitol | [Byzantium 1200](https://byzantium1200.com/capitolium.html): the porch stood on porphyry columns "whose exact number is unknown". [Wikipedia](https://en.wikipedia.org/wiki/Capitolium_of_Constantinople): a rectangle with exedrae on the south side, tiles of gilded bronze and a cross, and the reconstruction it links to is called tentative | Any measure, a plan, the number of columns |
| The Baths of Zeuxippus | [The Byzantine Legacy](https://www.thebyzantinelegacy.com/zeuxippos-bath): walls and statue bases came up in 1927 and 1928, with a small plan after Bassett. [Wikipedia](https://en.wikipedia.org/wiki/Baths_of_Zeuxippus): "roughly rectangular" | The whole outline, its size, a height, a roof |
| The Horrea Alexandrina and Theodosianum | Searches only: they stood by the harbour of Theodosius. The [article on the harbours](https://www.academia.edu/70120956/Reflections_on_the_archaeology_of_the_Late_Antique_and_Byzantine_harbours_of_Constantinople) could not be opened | Everything |

The best chance is the baths: the reports of the dig by Casson and Talbot Rice (1928, 1929)
and Bassett's plan are in print and were not read here. With a scan of one of them the part
that was dug could be drawn, and the rest left out.

## What goes, and why

| Today | Stood for | Why it goes |
|---|---|---|
| Church | databases | A church keeps no records |
| Baths | cache | Nobody goes to the baths to save a journey. A fountain does that |
| Scribe's room | functions | He writes all day. A function runs and stops |
| Hostel | queues | Guests stay the night. The bread steps are a real line with one loaf for each |
| Pigeon tower | subscriptions | I found no Byzantine source for pigeon post |
| Small arena | availability groups | It said nothing about them, and functions need it |
| Jetty | network interfaces | It stood far from any water |
| Small door | private endpoints | The palace's covered passages did exactly this |
| Monk's cell | also versions, aliases, layers, add-ons, extensions, revisions, executions, replica sets | Nine different things looked alike |

## Azure: 123 types

| Type | What it is | Building | |
|---|---|---|---|
| `microsoft.alertsmanagement/alerts` | Azure Monitor alert | Σκοπιά, alert or network watcher | stays |
| `microsoft.apimanagement/service` | API Management | Ἐπὶ τῶν δεήσεων, API Management | changes |
| `microsoft.app/containerapps` | Container app | Νεώριον, container app or service | stays |
| `microsoft.app/jobs` | Container Apps job | Δρόμων, container job | changes |
| `microsoft.app/managedenvironments` | Container Apps environment | Λιμήν τοῦ Νεωρίου, Container Apps environment | changes |
| `microsoft.authorization/locks` | Management lock | Ἅλυσις, management lock | changes |
| `microsoft.authorization/policyassignments` | Policy assignment | Ἔπαρχος, policy or rule | changes |
| `microsoft.authorization/policydefinitions` | Policy definition | Ἔπαρχος, policy or rule | changes |
| `microsoft.authorization/roleassignments` | Role assignment | Χρυσόβουλλον, grant | stays |
| `microsoft.cache/redis` | Redis cache | Νυμφαῖον, cache | changes |
| `microsoft.compute/availabilitysets` | Availability set | Κολληγιᾶτοι, availability or placement group | changes |
| `microsoft.compute/disks` | Managed disk | Πιθεών, disk or snapshot | stays |
| `microsoft.compute/galleries` | Compute gallery | Εἰκονογραφεῖον, machine image or gallery | changes |
| `microsoft.compute/images` | Image | Εἰκονογραφεῖον, machine image or gallery | changes |
| `microsoft.compute/proximityplacementgroups` | Proximity placement group | Κολληγιᾶτοι, availability or placement group | changes |
| `microsoft.compute/snapshots` | Snapshot | Πιθεών, disk or snapshot | stays |
| `microsoft.compute/sshpublickeys` | SSH public key | Σφραγίς, key pair or certificate | stays |
| `microsoft.compute/virtualmachines` | Virtual machine | Οἰκία, virtual machine | stays |
| `microsoft.compute/virtualmachines/extensions` | VM extension | Προσθήκη, VM extension | changes |
| `microsoft.compute/virtualmachinescalesets` | Scale set | Συνοικία, node pool or scale set | stays |
| `microsoft.containerinstance/containergroups` | Container group | Νεώριον, container app or service | stays |
| `microsoft.containerregistry/registries` | Container registry | Κεραμεῖον, container registry | stays |
| `microsoft.containerservice/managedclusters` | Kubernetes cluster | Μονή, cluster | stays |
| `microsoft.containerservice/managedclusters/agentpools` | Node pool | Συνοικία, node pool or scale set | stays |
| `microsoft.dbformysql/flexibleservers` | MySQL server | Γενικόν, database server | changes |
| `microsoft.dbforpostgresql/flexibleservers` | PostgreSQL server | Γενικόν, database server | changes |
| `microsoft.documentdb/databaseaccounts` | Cosmos DB account | Χαρτοφυλάκιον, document database | changes |
| `microsoft.eventgrid/domains` | Event Grid domain | Λογοθέσιον τοῦ δρόμου, messaging namespace or event domain | changes |
| `microsoft.eventgrid/domains/eventsubscriptions` | Event subscription | Ἀλλαγή, subscription or client | changes |
| `microsoft.eventgrid/domains/topics` | Event Grid domain topic | Δρόμος, topic | stays |
| `microsoft.eventgrid/domains/topics/eventsubscriptions` | Event subscription | Ἀλλαγή, subscription or client | changes |
| `microsoft.eventgrid/eventsubscriptions` | Event subscription | Ἀλλαγή, subscription or client | changes |
| `microsoft.eventgrid/namespaces` | Event Grid namespace | Λογοθέσιον τοῦ δρόμου, messaging namespace or event domain | changes |
| `microsoft.eventgrid/namespaces/cacertificates` | MQTT CA certificate | Σφραγίς, key pair or certificate | stays |
| `microsoft.eventgrid/namespaces/clientgroups` | MQTT client group | Ἀλλαγή, subscription or client | changes |
| `microsoft.eventgrid/namespaces/clients` | MQTT client | Ἀλλαγή, subscription or client | changes |
| `microsoft.eventgrid/namespaces/permissionbindings` | MQTT permission binding | Χρυσόβουλλον, grant | stays |
| `microsoft.eventgrid/namespaces/topics` | Namespace topic | Δρόμος, topic | stays |
| `microsoft.eventgrid/namespaces/topics/eventsubscriptions` | Event subscription | Ἀλλαγή, subscription or client | changes |
| `microsoft.eventgrid/namespaces/topicspaces` | MQTT topic space | Δρόμος, topic | stays |
| `microsoft.eventgrid/partnernamespaces` | Event Grid partner namespace | Ἔμβολος τῶν Βενετῶν, partner namespace or registration | changes |
| `microsoft.eventgrid/partnerregistrations` | Event Grid partner registration | Ἔμβολος τῶν Βενετῶν, partner namespace or registration | changes |
| `microsoft.eventgrid/systemtopics` | Event Grid system topic | Δρόμος, topic | stays |
| `microsoft.eventgrid/systemtopics/eventsubscriptions` | Event subscription | Ἀλλαγή, subscription or client | changes |
| `microsoft.eventgrid/topics` | Event Grid topic | Δρόμος, topic | stays |
| `microsoft.eventgrid/topics/eventsubscriptions` | Event subscription | Ἀλλαγή, subscription or client | changes |
| `microsoft.eventhub/namespaces` | Event Hubs namespace | Ἀγωγός, event stream | stays |
| `microsoft.eventhub/namespaces/authorizationrules` | Shared access policy | Σφραγίς, key pair or certificate | stays |
| `microsoft.eventhub/namespaces/eventhubs` | Event hub | Ἀγωγός, event stream | stays |
| `microsoft.eventhub/namespaces/eventhubs/authorizationrules` | Shared access policy | Σφραγίς, key pair or certificate | stays |
| `microsoft.eventhub/namespaces/eventhubs/consumergroups` | Consumer group | Κρουνός, consumer group | changes |
| `microsoft.eventhub/namespaces/networkrulesets` | Network rule set | Φρουρά, security group or rule | stays |
| `microsoft.insights/actiongroups` | Action group | Βίγλα, action group | changes |
| `microsoft.insights/autoscalesettings` | Autoscale setting | Ἀννώνα, autoscale setting | changes |
| `microsoft.insights/components` | Application Insights | Βιβλιοθήκη, logs and traces | stays |
| `microsoft.insights/diagnosticsettings` | Diagnostic setting | Νοτάριος, diagnostic setting | changes |
| `microsoft.insights/metricalerts` | Metric alert | Σκοπιά, alert or network watcher | stays |
| `microsoft.keyvault/vaults` | Key vault | Σκευοφυλάκιον, key vault or key ring | changes |
| `microsoft.logic/workflows` | Logic app | Μαγναύρα, logic app | changes |
| `microsoft.managedidentity/userassignedidentities` | Managed identity | Χαραγή, role or service identity | stays |
| `microsoft.management/managementgroups` | Management group | Παλάτιον, management group | stays |
| `microsoft.network/applicationgateways` | Application gateway | Τετράπυλον, application gateway | changes |
| `microsoft.network/applicationsecuritygroups` | Application security group | Φρουρά, security group or rule | stays |
| `microsoft.network/azurefirewalls` | Azure Firewall | Φρούριον, firewall | stays |
| `microsoft.network/bastionhosts` | Bastion host | Χαλκῆ, bastion | changes |
| `microsoft.network/dnszones` | DNS zone | Νοτιτία, DNS zone | changes |
| `microsoft.network/firewallpolicies` | Firewall policy | Ἔπαρχος, policy or rule | changes |
| `microsoft.network/loadbalancers` | Load balancer | Ἀγορά, load balancer | stays |
| `microsoft.network/natgateways` | NAT gateway | Κομμέρκιον, NAT gateway | stays |
| `microsoft.network/networkinterfaces` | Network interface | Πρόθυρον, network interface | changes |
| `microsoft.network/networksecuritygroups` | Network security group | Φρουρά, security group or rule | stays |
| `microsoft.network/networksecuritygroups/securityrules` | Security rule | Φρουρά, security group or rule | stays |
| `microsoft.network/networkwatchers` | Network watcher | Σκοπιά, alert or network watcher | stays |
| `microsoft.network/privatednszones` | Private DNS zone | Νοτιτία, DNS zone | changes |
| `microsoft.network/privatednszones/virtualnetworklinks` | Private DNS link | Νοτιτία, DNS zone | changes |
| `microsoft.network/privateendpoints` | Private endpoint | Διαβατικά, private endpoint or private link | changes |
| `microsoft.network/publicipaddresses` | Public IP | Σκάλα, public address | changes |
| `microsoft.network/routetables` | Route table | Μίλιον, route table or router | stays |
| `microsoft.network/routetables/routes` | Route | Μιλιάριον, single route | changes |
| `microsoft.network/trafficmanagerprofiles` | Traffic Manager profile | Φάρος, Traffic Manager | stays |
| `microsoft.network/trafficmanagerprofiles/azureendpoints` | Traffic Manager endpoint | Φάρος, Traffic Manager | stays |
| `microsoft.network/trafficmanagerprofiles/externalendpoints` | External endpoint | Φάρος, Traffic Manager | stays |
| `microsoft.network/trafficmanagerprofiles/nestedendpoints` | Nested endpoint | Φάρος, Traffic Manager | stays |
| `microsoft.network/virtualnetworkgateways` | VNet gateway | Πύλη, VPN or network gateway | stays |
| `microsoft.network/virtualnetworks` | Virtual network | Τείχη, network walls | land |
| `microsoft.network/virtualnetworks/subnets` | Subnet | Ῥεγεών, district | land |
| `microsoft.network/virtualnetworks/virtualnetworkpeerings` | VNet peering | Γέφυρα, peering or connection | stays |
| `microsoft.operationalinsights/workspaces` | Log Analytics | Βιβλιοθήκη, logs and traces | stays |
| `microsoft.relay/namespaces` | Relay namespace | Φρυκτός, relay | changes |
| `microsoft.relay/namespaces/authorizationrules` | Shared access policy | Σφραγίς, key pair or certificate | stays |
| `microsoft.relay/namespaces/hybridconnections` | Hybrid connection | Φρυκτός, relay | changes |
| `microsoft.relay/namespaces/hybridconnections/authorizationrules` | Shared access policy | Σφραγίς, key pair or certificate | stays |
| `microsoft.relay/namespaces/networkrulesets` | Network rule set | Φρουρά, security group or rule | stays |
| `microsoft.resources/deployments` | Template deployment | Μηχανικοί, template deployment | changes |
| `microsoft.resources/resourcegroups` | Resource group | Γειτονία, quarter | land |
| `microsoft.resources/subscriptions` | Subscription | Πόλις, city, with its landmark | land |
| `microsoft.servicebus/namespaces` | Service Bus namespace | Λογοθέσιον τοῦ δρόμου, messaging namespace or event domain | changes |
| `microsoft.servicebus/namespaces/authorizationrules` | Shared access policy | Σφραγίς, key pair or certificate | stays |
| `microsoft.servicebus/namespaces/networkrulesets` | Network rule set | Φρουρά, security group or rule | stays |
| `microsoft.servicebus/namespaces/queues` | Service Bus queue | Βαθμοί, queue | changes |
| `microsoft.servicebus/namespaces/queues/authorizationrules` | Shared access policy | Σφραγίς, key pair or certificate | stays |
| `microsoft.servicebus/namespaces/topics` | Service Bus topic | Δρόμος, topic | stays |
| `microsoft.servicebus/namespaces/topics/authorizationrules` | Shared access policy | Σφραγίς, key pair or certificate | stays |
| `microsoft.servicebus/namespaces/topics/subscriptions` | Service Bus subscription | Ἀλλαγή, subscription or client | changes |
| `microsoft.servicebus/namespaces/topics/subscriptions/rules` | Service Bus subscription rule | Ἔπαρχος, policy or rule | changes |
| `microsoft.sql/servers` | SQL server | Γενικόν, database server | changes |
| `microsoft.sql/servers/databases` | SQL database | Κῶδιξ, database or table | changes |
| `microsoft.sql/servers/firewallrules` | SQL firewall rule | Φρουρά, security group or rule | stays |
| `microsoft.storage/storageaccounts` | Storage account | Ὡρεῖον, object storage | stays |
| `microsoft.storage/storageaccounts/blobservices` | Blob service | Λογιστήριον, settings of a storage service | changes |
| `microsoft.storage/storageaccounts/blobservices/containers` | Blob container | Θόλος, blob container | changes |
| `microsoft.storage/storageaccounts/fileservices` | File service | Λογιστήριον, settings of a storage service | changes |
| `microsoft.storage/storageaccounts/fileservices/shares` | File share | Κινστέρνα, file share | stays |
| `microsoft.storage/storageaccounts/managementpolicies` | Storage lifecycle policy | Ἔπαρχος, policy or rule | changes |
| `microsoft.storage/storageaccounts/queueservices` | Queue service | Λογιστήριον, settings of a storage service | changes |
| `microsoft.storage/storageaccounts/queueservices/queues` | Storage queue | Βαθμοί, queue | changes |
| `microsoft.storage/storageaccounts/tableservices` | Table service | Λογιστήριον, settings of a storage service | changes |
| `microsoft.storage/storageaccounts/tableservices/tables` | Storage table | Κῶδιξ, database or table | changes |
| `microsoft.web/serverfarms` | App Service plan | Ἔμβολος, App Service plan | changes |
| `microsoft.web/sites` | App Service | Ἐργαστήριον, web app or static site | stays |
| `microsoft.web/sites/slots` | Deployment slot | Ἐργαστήριον, web app or static site | stays |
| `microsoft.web/staticsites` | Static web app | Ἐργαστήριον, web app or static site | stays |

`microsoft.web/sites` with `functionapp` in its field `kind` is a racecourse and not a workshop.

### Stored only: 16 more Azure types

| Type | Building |
|---|---|
| `microsoft.network/connections` | Γέφυρα, peering or connection |
| `microsoft.network/localnetworkgateways` | Σύμμαχος Πόλις, on-premises site |
| `microsoft.network/expressroutecircuits` | Ἐγνατία Ὁδός, dedicated circuit |
| `microsoft.network/virtualhubs` | Φιλαδέλφειον, transit hub |
| `microsoft.network/virtualwans` | Φιλαδέλφειον, transit hub |
| `microsoft.network/vpngateways` | Πύλη, VPN or network gateway |
| `microsoft.network/vpnsites` | Σύμμαχος Πόλις, on-premises site |
| `microsoft.network/publicipprefixes` | Σκάλα, public address |
| `microsoft.network/privatelinkservices` | Διαβατικά, private endpoint or private link |
| `microsoft.network/frontdoors` | Τετράπυλον, application gateway |
| `microsoft.compute/hostgroups` | Κολληγιᾶτοι, availability or placement group |
| `microsoft.cdn/profiles` | Τετράπυλον, application gateway |
| `microsoft.batch/batchaccounts` | Δρόμων, container job |
| `microsoft.operationsmanagement/solutions` | Βιβλιοθήκη, logs and traces |
| `microsoft.recoveryservices/vaults` | Ξενών, backup or recovery |
| `microsoft.dataprotection/backupvaults` | Ξενών, backup or recovery |

## AWS: 31 types

| Type | What it is | Building | |
|---|---|---|---|
| `aws::account` | Account | Πόλις, city, with its landmark | land |
| `aws::dynamodb::table` | DynamoDB table | Κῶδιξ, database or table | changes |
| `aws::ec2::eip` | Elastic IP | Σκάλα, public address | changes |
| `aws::ec2::instance` | EC2 instance | Οἰκία, virtual machine | stays |
| `aws::ec2::internetgateway` | Internet gateway | Λιμήν, internet gateway | stays |
| `aws::ec2::keypair` | Key pair | Σφραγίς, key pair or certificate | stays |
| `aws::ec2::natgateway` | NAT gateway | Κομμέρκιον, NAT gateway | stays |
| `aws::ec2::networkacl` | Network ACL | Φρουρά, security group or rule | stays |
| `aws::ec2::routetable` | Route table | Μίλιον, route table or router | stays |
| `aws::ec2::securitygroup` | Security group | Φρουρά, security group or rule | stays |
| `aws::ec2::subnet` | Subnet | Ῥεγεών, district | land |
| `aws::ec2::vpc` | Virtual private cloud | Τείχη, network walls | land |
| `aws::eks::accessentry` | EKS access entry | Χρυσόβουλλον, grant | stays |
| `aws::eks::addon` | EKS add-on | Διακονία, cluster add-on | changes |
| `aws::eks::cluster` | EKS cluster | Μονή, cluster | stays |
| `aws::eks::fargateprofile` | EKS Fargate profile | Μετόχιον, Fargate profile | changes |
| `aws::eks::nodegroup` | Node group | Συνοικία, node pool or scale set | stays |
| `aws::iam::instanceprofile` | Instance profile | Βεστιάριον, instance profile | changes |
| `aws::iam::oidcprovider` | OIDC identity provider | Σκρίνιον τῶν βαρβάρων, outside identity provider | changes |
| `aws::iam::policy` | IAM policy | Χρυσόβουλλον, grant | stays |
| `aws::iam::role` | IAM role | Χαραγή, role or service identity | stays |
| `aws::iam::user` | IAM user | Κλητορολόγιον, user | changes |
| `aws::lambda::alias` | Function alias | Δῆμος, function alias | changes |
| `aws::lambda::eventsourcemapping` | Event source mapping | Κάγκελλα, what starts a function (event source mapping) | changes |
| `aws::lambda::function` | Lambda function | Ιππόδρομος, function | changes |
| `aws::lambda::layerversion` | Lambda layer version | Στάβλος, function layer | changes |
| `aws::lambda::version` | Published version | Μνημεῖον Πορφυρίου, published version | changes |
| `aws::logs::loggroup` | Log group | Βιβλιοθήκη, logs and traces | stays |
| `aws::s3::bucket` | S3 bucket | Ὡρεῖον, object storage | stays |
| `aws::sqs::queue` | SQS queue | Βαθμοί, queue | changes |

## Google Cloud: 23 types

| Type | What it is | Building | |
|---|---|---|---|
| `cloudfunctions.googleapis.com/function` | Cloud Function | Ιππόδρομος, function | changes |
| `cloudkms.googleapis.com/cryptokey` | Encryption key | Βουλλωτήριον, encryption key | changes |
| `cloudkms.googleapis.com/keyring` | Key ring | Σκευοφυλάκιον, key vault or key ring | changes |
| `cloudresourcemanager.googleapis.com/project` | Project | Πόλις, city, with its landmark | land |
| `compute.googleapis.com/firewall` | Firewall rule | Φρουρά, security group or rule | stays |
| `compute.googleapis.com/instance` | Compute instance | Οἰκία, virtual machine | stays |
| `compute.googleapis.com/network` | VPC network | Τείχη, network walls | land |
| `compute.googleapis.com/route` | Route | Μιλιάριον, single route | changes |
| `compute.googleapis.com/router` | Cloud Router | Μίλιον, route table or router | stays |
| `compute.googleapis.com/subnetwork` | Subnetwork | Ῥεγεών, district | land |
| `container.googleapis.com/cluster` | GKE cluster | Μονή, cluster | stays |
| `container.googleapis.com/nodepool` | Node pool | Συνοικία, node pool or scale set | stays |
| `iam.googleapis.com/serviceaccount` | Service account | Χαραγή, role or service identity | stays |
| `iam.googleapis.com/workloadidentitypool` | Workload identity pool | Σκρίνιον τῶν βαρβάρων, outside identity provider | changes |
| `iam.googleapis.com/workloadidentitypoolprovider` | Identity provider | Σκρίνιον τῶν βαρβάρων, outside identity provider | changes |
| `pubsub.googleapis.com/snapshot` | Pub/Sub snapshot | Ὡρολόγιον, subscription snapshot | changes |
| `pubsub.googleapis.com/subscription` | Subscription | Ἀλλαγή, subscription or client | changes |
| `pubsub.googleapis.com/topic` | Pub/Sub topic | Δρόμος, topic | stays |
| `run.googleapis.com/execution` | Job execution | Πλοῦς, one execution of a job | changes |
| `run.googleapis.com/job` | Cloud Run job | Δρόμων, container job | changes |
| `run.googleapis.com/revision` | Revision | Σκαρίον, revision | changes |
| `run.googleapis.com/service` | Cloud Run service | Νεώριον, container app or service | stays |
| `storage.googleapis.com/bucket` | Storage bucket | Ὡρεῖον, object storage | stays |

## Kubernetes, in all three clouds: 5 types

| Type | What it is | Building | |
|---|---|---|---|
| `nimbus.kubernetes/deployments` | Deployment | Τράπεζα, deployment of pods | stays |
| `nimbus.kubernetes/nodes` | Node | Κοιτών, node | stays |
| `nimbus.kubernetes/pods` | Pod | Κελλίον, pod | stays |
| `nimbus.kubernetes/replicasets` | Replica set | Χορός, replica set | changes |
| `nimbus.kubernetes/services` | Service | Πυλωρός, Kubernetes service | changes |

## Every building

**Basis** says how far history carries it. *read*: the function is in the source named.
*general*: common knowledge of the period, no source read. *inferred*: my step from a
source. *invented*: made up in the style of the period. The match between the building and
the resource is mine throughout. Sizes are for the 3D world, where a plot is 24 m.

State is shown as now, on every kind: ring, column of light, lit windows, scaffolding,
ruin. The entry says it only where a building adds something of its own.

### Compute

**Ιππόδρομος, function** (`racecourse`, new)

- **In history:** The Hippodrome. A race day had about 24 races of seven laps. Up to eight chariots started from the gates, and the track was empty between races.
- **Why:** A function waits, starts on a signal, runs to its end and stops. Many can run at once.
- **Form:** A small track with a spine, starting gates at one end and a curved end. A chariot runs seven laps when a call to the function is recorded, never otherwise. Size: one plot.
- **Basis:** read, H1, H2

**Κάγκελλα, what starts a function (event source mapping)** (`gates`, new)

- **In history:** The carceres, the starting gates at the north end of the Hippodrome.
- **Why:** A mapping holds the function back until records arrive, then lets it run.
- **Form:** A row of arched gates. Open when enabled, shut when disabled. Size: small.
- **Basis:** read, H1

**Μνημεῖον Πορφυρίου, published version** (`victor`, new)

- **In history:** The statue bases of the charioteer Porphyrius on the spine of the track: seven are known and two survive.
- **Why:** A version is a record of one state, cut in stone and never changed.
- **Form:** A carved base with a bronze charioteer. The version number is on the plaque. Size: small.
- **Basis:** read, H3

**Δῆμος, function alias** (`factions`, new)

- **In history:** The Blues and the Greens, the racing factions.
- **Why:** An alias is the banner behind which a version runs, and its weights share races between two: a blue and green deployment, literally.
- **Form:** A viewing box with a blue and a green banner. Two weights make two banners of unlike length. Size: small.
- **Basis:** read, H4

**Στάβλος, function layer** (`stable`, new)

- **In history:** The stables and harness rooms that served the teams.
- **Why:** A layer is gear kept once and used by many functions.
- **Form:** A low range of stalls with harness on the wall. Size: small.
- **Basis:** inferred, H1

**Οἰκία, virtual machine** (`house`, kept)

- **In history:** The domus, the city house. The Notitia counts them for each region.
- **Why:** A whole household of its own: its own rooms, store and door.
- **Form:** As now. The height shows the size. Size: one plot.
- **Basis:** read, N1

**Συνοικία, node pool or scale set** (`insula`, kept)

- **In history:** The tenement: many like rooms under one owner.
- **Why:** Equal machines, added and removed together.
- **Form:** As now, with as many houses as the count says. Size: one plot.
- **Basis:** general

**Προσθήκη, VM extension** (`annex`, new)

- **In history:** A lean-to built on a house.
- **Why:** It has no life without its machine.
- **Form:** A small lean-to with a tool bench. Size: small.
- **Basis:** invented

**Κολληγιᾶτοι, availability or placement group** (`firewatch`, new)

- **In history:** The collegiati, the firemen the Notitia lists for each region. Zeno's building law asked for twelve feet between houses.
- **Why:** The group says how far apart machines stand, so that one fire does not take them all, or that they stand close.
- **Form:** A watch house with buckets, hooks and ladders. Size: small.
- **Basis:** read, N1, Z1

**Ἐργαστήριον, web app or static site** (`workshop`, kept)

- **In history:** A shop open to the street under the porticoes of the Mese.
- **Why:** It serves whoever comes to its door. A slot is a second shop, made ready behind.
- **Form:** As now. Size: one plot.
- **Basis:** read, M1

**Ἔμβολος, App Service plan** (`embolos`, new)

- **In history:** A colonnaded portico whose shops paid rent. A law of 424 gives the rents of the shops in the portico of Zeuxippus to the upkeep of the baths.
- **Why:** The plan is the building that is paid for. The apps are the shops in it.
- **Form:** A two-storey portico with shop bays. A bay is open for every app that names the plan. Size: one plot.
- **Basis:** read, C1

**Μαγναύρα, logic app** (`automaton`, new)

- **In history:** The throne of the Magnaura: lions that roared and birds that sang, moved by machinery, to awe visitors.
- **Why:** A trigger sets off fixed steps in a fixed order.
- **Form:** A throne hall with a golden tree and two lions. They move only for a recorded run. Size: one plot.
- **Basis:** read, G1

**Λιμήν τοῦ Νεωρίου, Container Apps environment** (`basin`, new)

- **In history:** The Neorion, the first harbour of the new city, with its docks.
- **Why:** The basin in which all the ships of one environment lie.
- **Form:** A walled basin with ship sheds round it. Size: one plot.
- **Basis:** read, P1

**Νεώριον, container app or service** (`shipyard`, kept)

- **In history:** A ship shed with a hull on the slip.
- **Why:** Goods travelled in jars, all alike: containers. The ship is the service that carries them.
- **Form:** As now. As many hulls as replicas. Size: one plot.
- **Basis:** read, P1

**Δρόμων, container job** (`dromon`, new)

- **In history:** The dromon, the oared warship that went out on an order and came home.
- **Why:** A job goes out, does its work and ends.
- **Form:** A galley in an open slip, oars drawn in. It is out while an execution runs. Size: one plot.
- **Basis:** general

**Πλοῦς, one execution of a job** (`voyage`, new)

- **In history:** One voyage.
- **Why:** It has a start, an end and an outcome.
- **Form:** A small galley at a mooring: under oars, home, or wrecked. Size: small.
- **Basis:** general

**Σκαρίον, revision** (`hull`, new)

- **In history:** A hull on the stocks.
- **Why:** Each is built once and kept. The newest one sails.
- **Form:** A hull on a timber cradle, launched when it carries traffic. Size: small.
- **Basis:** general

**Μηχανικοί, template deployment** (`lodge`, new)

- **In history:** The builders' lodge of the mechanikoi, as Anthemios and Isidoros were called.
- **Why:** A deployment is a plan that has others built.
- **Form:** An open lodge with a drawing floor, a crane and a model. Size: one plot.
- **Basis:** general

### Kubernetes

**Μονή, cluster** (`monastery`, kept)

- **In history:** The great monasteries, Stoudios and Pantokrator, lived by a written rule, the typikon.
- **Why:** A cluster keeps to a declared state. The control plane is its abbot.
- **Form:** As now, with its own ground. Size: own ground.
- **Basis:** read, T1, T2

**Κοιτών, node** (`dormitory`, kept)

- **In history:** The range where the monks slept.
- **Why:** Pods live on it.
- **Form:** As now. Size: one plot.
- **Basis:** general, T1

**Τράπεζα, deployment of pods** (`refectory`, kept)

- **In history:** The hall where the whole community met. The Pantokrator rule fixed the number of monks at 80.
- **Why:** A deployment fixes how many pods there are.
- **Form:** As now. The number on the plaque is the wanted one. Size: one plot.
- **Basis:** read, T2

**Χορός, replica set** (`choir`, new)

- **In history:** A monastery sang with two choirs, right and left, taking turns.
- **Why:** The old and the new replica set take over from each other.
- **Form:** A small chapel with one row of stalls. Size: small.
- **Basis:** general

**Κελλίον, pod** (`cell`, kept)

- **In history:** A monk's cell.
- **Why:** One pod, one small dwelling, easily left and taken up.
- **Form:** As now, and for pods only. Size: small.
- **Basis:** general, T1

**Πυλωρός, Kubernetes service** (`porter`, new)

- **In history:** The gatekeeper of a monastery, who receives whoever comes and calls the right brother.
- **Why:** A steady address before pods that change.
- **Form:** A gate lodge with a bell. The bell moves only for a recorded event. Size: small.
- **Basis:** general, T1

**Μετόχιον, Fargate profile** (`metochion`, new)

- **In history:** A monastery's dependency on somebody else's ground.
- **Why:** Pods of the cluster that live on no node of its own.
- **Form:** A small walled church house with the mother house's banner. Size: one plot.
- **Basis:** read, T3

**Διακονία, cluster add-on** (`diakonia`, new)

- **In history:** The service offices of a monastery: bakery, infirmary, lamps.
- **Why:** It serves the cluster and not the users.
- **Form:** A bakehouse with an oven. Size: small.
- **Basis:** general, T2

### Data

**Ὡρεῖον, object storage** (`granary`, kept)

- **In history:** The horrea, such as the Alexandrina in the ninth region.
- **Why:** Goods of any kind in bulk, by the sack.
- **Form:** As now. Size: one plot.
- **Basis:** read, N1

**Θόλος, blob container** (`bay`, new)

- **In history:** One vaulted bay of a granary.
- **Why:** A container is a part of its account and has its own door: open to all, or shut.
- **Form:** One vault with its own door. The door stands open when it is public. Size: small.
- **Basis:** inferred, N1

**Λογιστήριον, settings of a storage service** (`clerk`, new)

- **In history:** The clerk's desk of a store.
- **Why:** It holds only the settings of one part of the account.
- **Form:** A desk under an awning. Size: small.
- **Basis:** inferred

**Κῶδιξ, database or table** (`register`, new)

- **In history:** The tax registers of the empire. One, the Cadaster of Thebes, survives in part.
- **Why:** Rows under a key.
- **Form:** A hall with tall shelves of bound registers behind an arcade. Size: one plot.
- **Basis:** read, R1

**Γενικόν, database server** (`genikon`, new)

- **In history:** The Genikon, the office of the general taxes. That the registers lay there is my inference.
- **Why:** The server is the office. Its databases are the registers it keeps.
- **Form:** A strong three-storey office round a court. Size: one plot, taller.
- **Basis:** inferred, R1

**Χαρτοφυλάκιον, document database** (`chartophylakion`, new)

- **In history:** The chartophylax kept the documents and records of the Great Church.
- **Why:** Cosmos DB keeps documents, not only rows.
- **Form:** A two-storey record house with chests of scrolls. Size: one plot.
- **Basis:** read, R2

**Νυμφαῖον, cache** (`nymphaeum`, new)

- **In history:** The four nymphaea of the Notitia: basins in the city, filled from the aqueduct.
- **Why:** Water kept near at hand, so that nobody goes to the source.
- **Form:** A half dome over a basin with running spouts. Dry when no engine runs. Size: one plot.
- **Basis:** read, N2

**Κινστέρνα, file share** (`cistern`, kept)

- **In history:** The cisterns, from which many houses drew at the same time.
- **Why:** Many machines use one share at once.
- **Form:** As now. Size: one plot.
- **Basis:** read, N2

**Πιθεών, disk or snapshot** (`pithos`, kept)

- **In history:** A cellar of great jars, sunk in the floor of a house.
- **Why:** A disk belongs to a machine and keeps what is in it.
- **Form:** As now. A snapshot is one jar, sealed. Size: one plot.
- **Basis:** general

**Εἰκονογραφεῖον, machine image or gallery** (`iconshop`, new)

- **In history:** The icon painter copied a fixed model. By Theodore of Stoudios' teaching the copy bears the likeness of its prototype.
- **Why:** Many machines are made after one image.
- **Form:** A painter's workshop with one model and its copies. Size: one plot.
- **Basis:** read, I1

**Ὡρολόγιον, subscription snapshot** (`horologion`, new)

- **In history:** The clock house near the Augustaion.
- **Why:** The snapshot holds one instant of a subscription's backlog.
- **Form:** A front with a sundial and small doors. The hands stand at the snapshot's time. Size: small.
- **Basis:** read, O1

**Κεραμεῖον, container registry** (`kiln`, kept)

- **In history:** A potter's yard: jars made alike and stamped.
- **Why:** It keeps the images that containers are made from.
- **Form:** As now. Size: one plot.
- **Basis:** general

### Monitoring and recovery

**Βιβλιοθήκη, logs and traces** (`library`, kept)

- **In history:** The imperial library that Constantius II founded, with its copyists.
- **Why:** Everything written down and kept to be read later.
- **Form:** As now. Size: one plot.
- **Basis:** read, L1

**Νοτάριος, diagnostic setting** (`notary`, new)

- **In history:** A notary. The Book of the Eparch opens with their guild.
- **Why:** He writes down what happens in one place and sends it to the library.
- **Form:** A booth with a scribe. Size: small.
- **Basis:** read, E1

**Σκοπιά, alert or network watcher** (`watchtower`, kept)

- **In history:** A lookout tower.
- **Why:** It watches one thing and lights its fire. The fire burns only for an alert that has fired.
- **Form:** As now. Size: one plot.
- **Basis:** general, B1

**Βίγλα, action group** (`vigla`, new)

- **In history:** The Vigla, the regiment of the Watch, which guarded the palace.
- **Why:** An action group is who is woken.
- **Form:** A guardroom with shields and a bell. Size: one plot.
- **Basis:** read, V1

**Ἀννώνα, autoscale setting** (`annona`, new)

- **In history:** The prefect of the grain supply, who measured what the city needed.
- **Why:** It raises and lowers the number by the need.
- **Form:** An office with a great balance. Size: small.
- **Basis:** read, A1

**Ξενών, backup or recovery** (`hospital`, kept)

- **In history:** The hospital of the Pantokrator, with about fifty beds.
- **Why:** What is hurt is brought back.
- **Form:** As now. Size: one plot.
- **Basis:** read, T2

### Identity and rules

**Σκευοφυλάκιον, key vault or key ring** (`treasury`, changed)

- **In history:** The skeuophylakion of Hagia Sophia, the round house beside the church that kept the holy vessels. It still stands.
- **Why:** What is precious in one strong round house, given out only to those who may have it.
- **Form:** The present round vault, given the real form: banded brick and stone, three levels. Size: one plot.
- **Basis:** read, S1

**Βουλλωτήριον, encryption key** (`boulloterion`, new)

- **In history:** The iron tongs that struck a lead seal. They stayed with their owner, and only the seals went out.
- **Why:** A key never leaves the vault. Only its signatures do.
- **Form:** Great tongs on a block, inside the vault's yard. Size: small.
- **Basis:** general

**Σφραγίς, key pair or certificate** (`seal`, kept)

- **In history:** The lead seal that proved who sent a letter.
- **Why:** It proves who is speaking.
- **Form:** As now. Size: small.
- **Basis:** general

**Χαραγή, role or service identity** (`mint`, kept)

- **In history:** The imperial mint: a coin is taken everywhere for the face on it.
- **Why:** It gives out tokens that are taken for whose they are.
- **Form:** As now. Size: one plot.
- **Basis:** general

**Βεστιάριον, instance profile** (`vestiarion`, new)

- **In history:** The Vestiarion, the imperial wardrobe office, later the treasury. That robes of office came from it is my inference.
- **Why:** The profile is the robe of office that a machine puts on to act in a role.
- **Form:** A wardrobe hall with robes on stands. Size: small.
- **Basis:** inferred, V2

**Κλητορολόγιον, user** (`kletorologion`, new)

- **In history:** The list of 899 that gives every office holder his rank.
- **Why:** A user is one named person on the list.
- **Form:** A lectern with a roll of names. Size: small.
- **Basis:** read, K1

**Σκρίνιον τῶν βαρβάρων, outside identity provider** (`barbaroi`, new)

- **In history:** The Bureau of Barbarians, which kept the records of dealings with foreigners.
- **Why:** It vouches for people whom another power has already named.
- **Form:** An office with foreign banners at the door. Size: one plot.
- **Basis:** read, F1

**Χρυσόβουλλον, grant** (`chrysobull`, kept)

- **In history:** A decree with the emperor's gold seal, which gave a right to somebody.
- **Why:** Who may do what, and where.
- **Form:** As now, and for grants only. Size: small.
- **Basis:** read, X1

**Ἔπαρχος, policy or rule** (`eparch`, new)

- **In history:** The Eparch governed the city and its guilds by the Book of the Eparch.
- **Why:** A rule for everyone in a place, not a gift to one.
- **Form:** The Praetorium: a court front with an open book. Size: one plot.
- **Basis:** read, E1, E2

**Ἅλυσις, management lock** (`chain`, new)

- **In history:** The great chain that closed the Golden Horn.
- **Why:** While it hangs, nothing gets out or in: nothing can be deleted or changed.
- **Form:** A chain between two short towers, at the place it locks. Size: small.
- **Basis:** read, J1

**Παλάτιον, management group** (`palace`, kept)

- **In history:** The Great Palace.
- **Why:** It rules over whole cities.
- **Form:** As now. Size: one plot, tall.
- **Basis:** read, D1

### Messaging

**Λογοθέσιον τοῦ δρόμου, messaging namespace or event domain** (`logothesion`, new)

- **In history:** The office of the logothete of the dromos, head of the imperial post.
- **Why:** It holds many topics and queues and carries nothing itself.
- **Form:** An office with a courtyard and post horses. Size: one plot.
- **Basis:** read, D2

**Δρόμος, topic** (`dromos`, kept)

- **In history:** The imperial post.
- **Why:** A message handed in here goes out to every station that asked for it.
- **Form:** As now. A rider only for a recorded delivery. Size: one plot.
- **Basis:** read, D2, D3

**Ἀλλαγή, subscription or client** (`station`, changed)

- **In history:** The change stations of the post, with fresh horses.
- **Why:** Each receives the post of one road.
- **Form:** A small stable with two stalls. It replaces the pigeon tower, for which I have no Byzantine source. Size: small.
- **Basis:** read, D3

**Βαθμοί, queue** (`steps`, new)

- **In history:** The bread steps. By law each loaf was given out on the steps, in public, to a person named on a bronze tablet there. A modern study counts 117 in the Notitia.
- **Why:** A line in order, and each message handed to one taker.
- **Form:** A flight of steps with a counter and a bronze tablet, and one person for each message that waits, as far as there is room. The number is on the plaque. Size: one plot.
- **Basis:** read, B2, B3

**Ἀγωγός, event stream** (`aqueduct`, kept)

- **In history:** The aqueduct of Valens.
- **Why:** It flows on whether or not anybody drinks.
- **Form:** As now. As many channels as partitions. Size: one plot.
- **Basis:** read, N2

**Κρουνός, consumer group** (`outlet`, new)

- **In history:** A public spout fed by the aqueduct.
- **Why:** Each group draws the whole stream at its own pace.
- **Form:** A wall spout with a basin. Size: small.
- **Basis:** general, N2

**Φρυκτός, relay** (`signalfire`, new)

- **In history:** The beacon line from Loulon to the capital, 720 km in about an hour.
- **Why:** A relay passes a signal on and keeps nothing.
- **Form:** A beacon on a rock. It burns while the connection has a listener, if the API says so. Size: one plot.
- **Basis:** read, B1

**Ἔμβολος τῶν Βενετῶν, partner namespace or registration** (`latins`, new)

- **In history:** The Venetian quarter with its own shops, church and bakery, granted in 1082.
- **Why:** An outside partner with a place of its own in the city.
- **Form:** A small quay house with a lion banner. Size: one plot.
- **Basis:** read, W1

### Network

**Φρουρά, security group or rule** (`guard`, kept)

- **In history:** The guards at a gate.
- **Why:** They let through or turn away, by a list.
- **Form:** As now. A rule is one guard. Size: small.
- **Basis:** read, V3

**Φρούριον, firewall** (`fortress`, kept)

- **In history:** A fort.
- **Why:** All traffic is made to pass through it.
- **Form:** As now, without the chain, which is the lock's. Size: one plot.
- **Basis:** general

**Χαλκῆ, bastion** (`chalke`, new)

- **In history:** The Chalke, the bronze entrance hall of the Great Palace.
- **Why:** The one guarded door to houses that have no door to the street.
- **Form:** A domed gatehouse with bronze doors. Size: one plot.
- **Basis:** read, Y1

**Πύλη, VPN or network gateway** (`gatehouse`, kept)

- **In history:** A gate of the land walls.
- **Why:** A road from outside ends here.
- **Form:** As now. Size: one plot.
- **Basis:** general

**Διαβατικά, private endpoint or private link** (`passage`, changed)

- **In history:** The palace had covered passages. One led from the Daphne to the emperor's box in the Hippodrome.
- **Why:** You reach a public building without setting foot in the street.
- **Form:** A covered passage on arches from the subnet to the service. It replaces the small door. Size: small.
- **Basis:** read, D1

**Κομμέρκιον, NAT gateway** (`customs`, kept)

- **In history:** The customs, where the kommerkiarios sat.
- **Why:** Everything leaves by one door, under one seal.
- **Form:** As now. Size: one plot.
- **Basis:** read, U1

**Ἀγορά, load balancer** (`market`, kept)

- **In history:** A market square: buyers spread over the stalls.
- **Why:** Requests spread over like servers.
- **Form:** As now, and for plain load balancing only. Size: one plot.
- **Basis:** general

**Τετράπυλον, application gateway** (`tetrapylon`, new)

- **In history:** A four-way arch over a crossing.
- **Why:** Where you go depends on what you ask for: host and path.
- **Form:** An arch with four ways, one road for each rule. Size: one plot.
- **Basis:** read, Q1

**Ἐπὶ τῶν δεήσεων, API Management** (`petitions`, new)

- **In history:** The master of petitions, who received every petition and answered it.
- **Why:** One desk before many offices. It checks who asks.
- **Form:** A hall with a counter and a waiting line. Size: one plot.
- **Basis:** read, Q2

**Μίλιον, route table or router** (`milion`, kept)

- **In history:** The Milion, from which every road was measured.
- **Why:** It says which way leads where.
- **Form:** As now. Size: one plot.
- **Basis:** read, M2

**Μιλιάριον, single route** (`milestone`, new)

- **In history:** A milestone.
- **Why:** One road, one destination.
- **Form:** A stone with the destination cut in it. Size: small.
- **Basis:** read, M2

**Νοτιτία, DNS zone** (`notitia`, new)

- **In history:** The Notitia, the list of every region, street and building of the city.
- **Why:** It turns a name into a place.
- **Form:** An office with a great wall list. A link to a network is a copy of the list. Size: one plot.
- **Basis:** read, N1

**Φάρος, Traffic Manager** (`lighthouse`, kept)

- **In history:** A lighthouse.
- **Why:** It tells a ship which harbour to make for. An endpoint is one harbour light.
- **Form:** As now, and for traffic direction only. Size: one plot.
- **Basis:** read, B1

**Πρόθυρον, network interface** (`porch`, changed)

- **In history:** The porch of a house on the street.
- **Why:** A machine's own door to its network, with its address. It replaces the jetty, which stood far from any water.
- **Form:** A porch with two columns and the address over the door. Size: small.
- **Basis:** general

**Γέφυρα, peering or connection** (`bridge`, kept)

- **In history:** A stone bridge.
- **Why:** Two places joined, each still its own.
- **Form:** As now. Size: one plot.
- **Basis:** general

**Σκάλα, public address** (`skala`, changed)

- **In history:** The skalai, the landing stages of the Golden Horn.
- **Why:** A numbered place where the outside can land.
- **Form:** A stone landing stage with its number. Size: small.
- **Basis:** read, P2

**Λιμήν, internet gateway** (`harbour`, kept)

- **In history:** A harbour in the sea walls.
- **Why:** The one opening of a network to the sea, which is the internet.
- **Form:** As now, larger than a landing stage. Size: one plot.
- **Basis:** read, P1

**Ἐγνατία Ὁδός, dedicated circuit** (`causeway`, kept)

- **In history:** The Via Egnatia, the paved road from the capital to the Adriatic.
- **Why:** A road of your own, not over the open sea.
- **Form:** As now, with its real name. Size: one plot.
- **Basis:** read, M3

**Φιλαδέλφειον, transit hub** (`forum`, kept)

- **In history:** The Philadelphion, where the Mese parted in two.
- **Why:** Roads meet and part, and nobody lives there.
- **Form:** As now, with its real name. Size: one plot.
- **Basis:** read, M4

**Σύμμαχος Πόλις, on-premises site** (`ally`, kept)

- **In history:** A city that is not ours.
- **Why:** A network that Nimbus does not hold.
- **Form:** As now. Size: own ground.
- **Basis:** invented

**Πανδοχεῖον, outside service** (`inn`, kept)

- **In history:** An inn on the road.
- **Why:** Somebody else's host, named by a resource here.
- **Form:** As now. Size: one plot.
- **Basis:** general

### Other

**Κτίσμα, any type nobody mapped** (`building`, kept)

- **Why:** It says only that something is here.
- **Form:** As now. Size: one plot.
- **Basis:** -

## Sources

Read on 2026-12-25. Most are encyclopedia articles and not the scholarship behind them.

- **H1.** [Hippodrome of Constantinople](https://en.wikipedia.org/wiki/Hippodrome_of_Constantinople).
- **H2.** [World History Encyclopedia, The Hippodrome of Constantinople. The number of races differs by period: 24 or 25 in the sixth century, eight by the tenth](https://www.worldhistory.org/article/1158/the-hippodrome-of-constantinople/).
- **H3.** [Porphyrius the Charioteer](https://en.wikipedia.org/wiki/Porphyrius_the_Charioteer).
- **H4.** [Chariot racing](https://en.wikipedia.org/wiki/Chariot_racing).
- **N1.** [14 regions of Constantinople, and the Notitia's Latin text at Livius](https://en.wikipedia.org/wiki/14_regions_of_Constantinople).
- **N2.** [Water supply sources, translated by Bardill and Krausmüller](https://archaeologydataservice.ac.uk/catalogue/adsdata/arch-3297-1/dissemination/jrs_11/Appendix.pdf).
- **Z1.** [C. Saliou, Construire en capitale, with the text of Zeno's law](https://halshs.archives-ouvertes.fr/halshs-01959597).
- **M1.** [Mese](https://en.wikipedia.org/wiki/Mese_(Constantinople)).
- **C1.** [Theodosian Code 15.1.52, in the same collection as N2](https://archaeologydataservice.ac.uk/catalogue/adsdata/arch-3297-1/dissemination/jrs_11/Appendix.pdf).
- **G1.** [Magnaura](https://en.wikipedia.org/wiki/Magnaura).
- **P1.** [Neorion Harbour](https://en.wikipedia.org/wiki/Neorion_Harbour).
- **P2.** [P. Schreiner on the landing stages. Only its summary was read](https://books.ub.uni-heidelberg.de/propylaeum/catalog/view/911/1531/96880).
- **T1.** [Typikon](https://en.wikipedia.org/wiki/Typikon).
- **T2.** [Typikon of the Pantokrator, excerpt. The number of beds differs by source, from 50 to 70](https://artofthemiddleages.com/s/main/item/4390).
- **T3.** [Metochion](https://en.wikipedia.org/wiki/Metochion).
- **R1.** [Logothetes tou genikou](https://en.wikipedia.org/wiki/Logothetes_tou_genikou).
- **R2.** [Chartophylax](https://en.wikipedia.org/wiki/Chartophylax).
- **I1.** [A. Cutler, Model and Copy in Byzantium. Only its summary was read](https://core-prod.cambridgecore.org/core/services/aop-cambridge-core/content/view/8DC008B8FB6F3A04E567F76106BBB2F3/S0392192100323045a.pdf/model-and-copy-in-byzantium.pdf).
- **O1.** [On the horologia of the Augustaion](https://austriaca.at:443/0xc1aa5576%200x00323489.pdf).
- **L1.** [Imperial Library of Constantinople](https://en.wikipedia.org/wiki/Imperial_Library_of_Constantinople).
- **E1.** [Book of the Prefect](https://en.wikipedia.org/wiki/Book_of_the_Prefect).
- **E2.** [Praefectus urbi](https://en.wikipedia.org/wiki/Praefectus_urbi).
- **B1.** [Byzantine beacon system](https://en.wikipedia.org/wiki/Byzantine_beacon_system).
- **V1.** [Droungarios of the Watch](https://en.wikipedia.org/wiki/Droungarios_of_the_Watch).
- **A1.** [Cura annonae](https://en.wikipedia.org/wiki/Cura_annonae).
- **S1.** [Hagia Sophia](https://en.wikipedia.org/wiki/Hagia_Sophia).
- **V2.** [Vestiarion](https://en.wikipedia.org/wiki/Vestiarion).
- **K1.** [Kanikleios, which cites the list](https://en.wikipedia.org/wiki/Kanikleios).
- **F1.** [Bureau of Barbarians](https://en.wikipedia.org/wiki/Bureau_of_Barbarians).
- **X1.** [Golden bull](https://en.wikipedia.org/wiki/Golden_bull).
- **J1.** [Golden Horn](https://en.wikipedia.org/wiki/Golden_Horn).
- **D1.** [Great Palace of Constantinople](https://en.wikipedia.org/wiki/Great_Palace_of_Constantinople).
- **D2.** [Logothetes tou dromou](https://en.wikipedia.org/wiki/Logothetes_tou_dromou).
- **D3.** [Cursus publicus](https://en.wikipedia.org/wiki/Cursus_publicus).
- **B2.** [Theodosian Code 14.17, Latin](https://droitromain.univ-grenoble-alpes.fr/Constitutiones/CTh14.html).
- **B3.** [The number 117, quoted from Matthews](https://books.openedition.org/cvz/33815?lang=en).
- **W1.** [Byzantine–Venetian treaty of 1082](https://en.wikipedia.org/wiki/Byzantine%E2%80%93Venetian_treaty_of_1082).
- **V3.** [Excubitors](https://en.wikipedia.org/wiki/Excubitors).
- **Y1.** [Chalke](https://en.wikipedia.org/wiki/Chalke).
- **U1.** [Kommerkiarios](https://en.wikipedia.org/wiki/Kommerkiarios).
- **Q1.** [Tetrapylon](https://en.wikipedia.org/wiki/Tetrapylon).
- **Q2.** [Epi ton deeseon](https://en.wikipedia.org/wiki/Epi_ton_deeseon).
- **M2.** [Milion](https://en.wikipedia.org/wiki/Milion).
- **M3.** [Via Egnatia](https://en.wikipedia.org/wiki/Via_Egnatia).
- **M4.** [Philadelphion](https://en.wikipedia.org/wiki/Philadelphion).
- **U2.** [University of Constantinople](https://en.wikipedia.org/wiki/University_of_Constantinople).

Looked for and not found, so not used: the "House of Lamps", a silk market said to be lit
at night on the Mese; the number of firemen; a register of names kept by the *magister
census*.
