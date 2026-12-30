package fate

// rowPairs says of every two rows whether they can fire in one file that the old parser
// takes. Each row has a mark for each of those after it, in the order of Rows:
//
//   - both fire in one file, on things of their own
//     =  so they do, and also where the parts of the two stand under the same ids
//
// Every pair has one of the two marks, so none is taken to be impossible. That a pair has
// a + says that these files do not bring it together under the same ids, and not that no
// file can. A row that is new needs a part (see parts) and a mark for each other row. If two
// rows ever exclude each other, this is the place for a mark of its own with the reason.
var rowPairs = []struct{ row, marks string }{
	{"entry-dockerfile", "=========================================================="},
	{"entry-runtime-target", "========================================================="},
	{"entry-env-file", "========================================================"},
	{"trigger-keys", "======================================================="},
	{"http-repeated", "======================================================"},
	{"http-repeated-otherwise", "====================================================="},
	{"queue-repeated", "=====+=============================================="},
	{"queue-repeated-otherwise", "====+=============================================="},
	{"trigger-stream", "=================================================="},
	{"http-path", "================================================="},
	{"http-public", "================================================"},
	{"queue-from", "==============================================="},
	{"queue-not-used", "=============================================="},
	{"cron-path", "============================================="},
	{"wagon-path", "+==========================================="},
	{"wagon-provider", "++++++=================================+++="},
	{"wagon-dockerfile", "=========================================="},
	{"wagon-env-file", "========================================="},
	{"wagon-uses", "========================================"},
	{"wagon-impl", "======================================="},
	{"wagon-image-target", "+===========+===========++++===+++++=="},
	{"wagon-image-target-elsewhere", "====================================="},
	{"resource-stream", "+=+==+=++++====================+===="},
	{"resource-llm", "=+==+=++++====================+===="},
	{"resource-by-id", "========+===========+============="},
	{"resource-kind", "===+++==========================="},
	{"resource-user", "================================"},
	{"resource-password", "==============================="},
	{"database-name", "++============================"},
	{"database-name-elsewhere", "++++====================+===="},
	{"database-name-default", "+++====================+===="},
	{"database-name-null", "++====================+===="},
	{"shared-type-name", "=========================="},
	{"shared-type-value", "===++=++===++++=====+++=="},
	{"secret-from", "+=+====================="},
	{"secret-path-environment", "++====================="},
	{"secret-path-store", "+====================="},
	{"secret-name-default", "=======++++===+++++=="},
	{"runtime-fargate", "======++++===+++++=="},
	{"default-by-id", "==================="},
	{"override-by-id", "+===+============="},
	{"override-mode-by-id", "===+============="},
	{"override-kind", "+==============="},
	{"override-kind-managed", "==============="},
	{"aws-profile", "+============="},
	{"aws-profile-default", "+++======+==="},
	{"backend-lacks", "++======+==="},
	{"backend-lacks-region", "+======+==="},
	{"backend-defaults", "======+==="},
	{"target-vpc", "========="},
	{"target-cloud_map_namespace", "========"},
	{"target-ecs_cluster_name", "======="},
	{"entry-lambda", "++++=="},
	{"entry-batch", "+++=="},
	{"entry-left-out", "+++="},
	{"entries-default-fargate", "++="},
	{"entries-default-compose", "+="},
	{"wagon-lambda", "="},
	{"unknown-key", ""},
}
