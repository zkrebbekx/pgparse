package pgparse

import "strings"

// utilityStmt is a statement that renders itself. The four query statements are
// not among them: the deparser and the walker know their parts.
type utilityStmt interface {
	Stmt
	deparse(d *deparser)
}

// isStmt reports whether s is a T.
func isStmt[T Stmt](s Stmt) bool {
	_, ok := s.(T)
	return ok
}

// isQueryStmt reports whether s is a SELECT, INSERT, UPDATE or DELETE.
func isQueryStmt(s Stmt) bool {
	return isStmt[*SelectStmt](s) || isStmt[*InsertStmt](s) || isStmt[*UpdateStmt](s) || isStmt[*DeleteStmt](s)
}

// isPreparable reports whether s can follow PREPARE name AS.
func isPreparable(s Stmt) bool { return isQueryStmt(s) || isStmt[*MergeStmt](s) }

// firstWord returns the current token in lower case when it is a word that starts
// a utility statement, or "".
func (p *parser) firstWord() string {
	t := &p.toks[p.pos]
	if t.Type != TokenIdent && t.Type != TokenKeyword {
		return ""
	}
	var buf [16]byte // Longer than each word that starts a utility statement.
	word := p.text(t)
	if len(word) > len(buf) {
		return ""
	}
	for i := range len(word) {
		buf[i] = lowerByte(word[i])
	}
	if _, ok := utilityClass(string(buf[:len(word)])); !ok {
		return ""
	}
	return string(buf[:len(word)])
}

// parseUtility parses a utility statement that starts with word. The CTEs of a WITH
// clause are valid for MERGE only.
func (p *parser) parseUtility(word string, with []*CTE) (Stmt, error) {
	return p.orRaw(func() Stmt {
		if word == "merge" {
			return p.mergeStmt(with)
		}
		if with != nil {
			p.fail()
			return nil
		}
		p.advance()
		if s := p.sessionStmt(word); s != nil {
			return s
		}
		return p.maintenanceStmt(word)
	})
}

// sessionStmt parses the rest of a statement that controls the session. It returns
// nil for another first word.
func (p *parser) sessionStmt(word string) Stmt {
	switch word {
	case "begin", "commit", "rollback", "savepoint", "release":
		return p.transaction(strings.ToUpper(word))
	case "start":
		p.want("TRANSACTION")
		return p.transaction("START TRANSACTION")
	case wordEnd:
		return p.transaction("COMMIT")
	case "abort":
		return p.transaction("ROLLBACK")
	case wordSet:
		return p.setStmt()
	case "reset":
		return p.resetStmt()
	case "show":
		return p.showStmt()
	case "prepare":
		return p.prepareStmt()
	case "execute":
		return p.executeStmt()
	case "deallocate":
		return p.deallocateStmt()
	case "declare":
		return p.declareStmt()
	case wordFetch, wordMove:
		return p.fetchStmt(&FetchStmt{Move: word == wordMove})
	case "close":
		if p.eat("ALL") {
			return &CloseStmt{All: true}
		}
		return &CloseStmt{Cursor: p.name()}
	case "listen":
		return &ListenStmt{Channel: p.name()}
	case "unlisten":
		if p.eatTok(TokenStar) {
			return &UnlistenStmt{All: true}
		}
		return &UnlistenStmt{Channel: p.name()}
	case "notify":
		return p.notifyStmt()
	case "load":
		return &LoadStmt{File: p.str()}
	case "discard":
		return p.discardStmt()
	case "checkpoint":
		return &CheckpointStmt{}
	}
	return nil
}

// maintenanceStmt parses the rest of the other utility statements.
func (p *parser) maintenanceStmt(word string) Stmt {
	switch word {
	case "explain":
		return p.explainStmt()
	case "copy":
		return p.copyStmt()
	case "truncate":
		return p.truncateStmt()
	case "lock":
		return p.lockStmt()
	case "vacuum":
		return p.vacuumStmt(&VacuumStmt{})
	case wordAnalyze, wordAnalyse:
		return p.vacuumStmt(&VacuumStmt{Analyze: true})
	case "cluster":
		return p.clusterStmt()
	case "reindex":
		return p.reindexStmt()
	case "refresh":
		return p.refreshStmt()
	case "call":
		return p.callStmt()
	case "do":
		return p.doStmt()
	case wordGrant:
		return p.grantStmt()
	case "revoke":
		return p.revokeStmt()
	case "comment":
		return p.commentStmt()
	case "security":
		return p.securityLabelStmt()
	case "reassign":
		return p.reassignStmt()
	case "import":
		return p.importStmt()
	}
	p.fail()
	return nil
}

func (*TransactionStmt) node()                  {}
func (*SetStmt) node()                          {}
func (*ResetStmt) node()                        {}
func (*ShowStmt) node()                         {}
func (*SetConstraintsStmt) node()               {}
func (*AlterSystemStmt) node()                  {}
func (*PrepareStmt) node()                      {}
func (*ExecuteStmt) node()                      {}
func (*DeallocateStmt) node()                   {}
func (*DeclareCursorStmt) node()                {}
func (*FetchStmt) node()                        {}
func (*CloseStmt) node()                        {}
func (*ListenStmt) node()                       {}
func (*UnlistenStmt) node()                     {}
func (*NotifyStmt) node()                       {}
func (*LoadStmt) node()                         {}
func (*DiscardStmt) node()                      {}
func (*CheckpointStmt) node()                   {}
func (*ExplainStmt) node()                      {}
func (*CopyStmt) node()                         {}
func (*MergeStmt) node()                        {}
func (*TruncateStmt) node()                     {}
func (*LockStmt) node()                         {}
func (*VacuumStmt) node()                       {}
func (*ClusterStmt) node()                      {}
func (*ReindexStmt) node()                      {}
func (*RefreshMatViewStmt) node()               {}
func (*CallStmt) node()                         {}
func (*DoStmt) node()                           {}
func (*GrantStmt) node()                        {}
func (*GrantRoleStmt) node()                    {}
func (*AlterDefaultPrivilegesStmt) node()       {}
func (*CreateRoleStmt) node()                   {}
func (*AlterRoleStmt) node()                    {}
func (*AlterRoleSetStmt) node()                 {}
func (*ReassignOwnedStmt) node()                {}
func (*DropOwnedStmt) node()                    {}
func (*CommentStmt) node()                      {}
func (*SecurityLabelStmt) node()                {}
func (*CreateDatabaseStmt) node()               {}
func (*AlterDatabaseStmt) node()                {}
func (*CreateTablespaceStmt) node()             {}
func (*AlterTablespaceStmt) node()              {}
func (*CreateFunctionStmt) node()               {}
func (*ReturnStmt) node()                       {}
func (*AlterFunctionStmt) node()                {}
func (*CreateTriggerStmt) node()                {}
func (*CreateEventTriggerStmt) node()           {}
func (*AlterEventTriggerStmt) node()            {}
func (*CreateRuleStmt) node()                   {}
func (*CreatePolicyStmt) node()                 {}
func (*AlterPolicyStmt) node()                  {}
func (*CreateCastStmt) node()                   {}
func (*CreateTransformStmt) node()              {}
func (*CreateLanguageStmt) node()               {}
func (*AlterObjectStmt) node()                  {}
func (*DefineStmt) node()                       {}
func (*CreateTypeStmt) node()                   {}
func (*AlterTypeStmt) node()                    {}
func (*AlterEnumStmt) node()                    {}
func (*CreateDomainStmt) node()                 {}
func (*AlterDomainStmt) node()                  {}
func (*AlterOperatorStmt) node()                {}
func (*CreateOperatorClassStmt) node()          {}
func (*CreateOperatorFamilyStmt) node()         {}
func (*AlterOperatorFamilyStmt) node()          {}
func (*CreateConversionStmt) node()             {}
func (*AlterTextSearchDictionaryStmt) node()    {}
func (*AlterTextSearchConfigurationStmt) node() {}
func (*CreateStatisticsStmt) node()             {}
func (*AlterStatisticsStmt) node()              {}
func (*CreateAccessMethodStmt) node()           {}
func (*CreateSequenceStmt) node()               {}
func (*AlterSequenceStmt) node()                {}
func (*CreateSchemaStmt) node()                 {}
func (*CreateExtensionStmt) node()              {}
func (*AlterExtensionStmt) node()               {}
func (*ForeignDataWrapperStmt) node()           {}
func (*CreateServerStmt) node()                 {}
func (*AlterServerStmt) node()                  {}
func (*UserMappingStmt) node()                  {}
func (*ImportForeignSchemaStmt) node()          {}
func (*CreatePublicationStmt) node()            {}
func (*AlterPublicationStmt) node()             {}
func (*CreateSubscriptionStmt) node()           {}
func (*AlterSubscriptionStmt) node()            {}
func (*CreateTableAsStmt) node()                {}
func (*AlterTablespaceMoveStmt) node()          {}

func (*TransactionStmt) stmt()                  {}
func (*SetStmt) stmt()                          {}
func (*ResetStmt) stmt()                        {}
func (*ShowStmt) stmt()                         {}
func (*SetConstraintsStmt) stmt()               {}
func (*AlterSystemStmt) stmt()                  {}
func (*PrepareStmt) stmt()                      {}
func (*ExecuteStmt) stmt()                      {}
func (*DeallocateStmt) stmt()                   {}
func (*DeclareCursorStmt) stmt()                {}
func (*FetchStmt) stmt()                        {}
func (*CloseStmt) stmt()                        {}
func (*ListenStmt) stmt()                       {}
func (*UnlistenStmt) stmt()                     {}
func (*NotifyStmt) stmt()                       {}
func (*LoadStmt) stmt()                         {}
func (*DiscardStmt) stmt()                      {}
func (*CheckpointStmt) stmt()                   {}
func (*ExplainStmt) stmt()                      {}
func (*CopyStmt) stmt()                         {}
func (*MergeStmt) stmt()                        {}
func (*TruncateStmt) stmt()                     {}
func (*LockStmt) stmt()                         {}
func (*VacuumStmt) stmt()                       {}
func (*ClusterStmt) stmt()                      {}
func (*ReindexStmt) stmt()                      {}
func (*RefreshMatViewStmt) stmt()               {}
func (*CallStmt) stmt()                         {}
func (*DoStmt) stmt()                           {}
func (*GrantStmt) stmt()                        {}
func (*GrantRoleStmt) stmt()                    {}
func (*AlterDefaultPrivilegesStmt) stmt()       {}
func (*CreateRoleStmt) stmt()                   {}
func (*AlterRoleStmt) stmt()                    {}
func (*AlterRoleSetStmt) stmt()                 {}
func (*ReassignOwnedStmt) stmt()                {}
func (*DropOwnedStmt) stmt()                    {}
func (*CommentStmt) stmt()                      {}
func (*SecurityLabelStmt) stmt()                {}
func (*CreateDatabaseStmt) stmt()               {}
func (*AlterDatabaseStmt) stmt()                {}
func (*CreateTablespaceStmt) stmt()             {}
func (*AlterTablespaceStmt) stmt()              {}
func (*CreateFunctionStmt) stmt()               {}
func (*ReturnStmt) stmt()                       {}
func (*AlterFunctionStmt) stmt()                {}
func (*CreateTriggerStmt) stmt()                {}
func (*CreateEventTriggerStmt) stmt()           {}
func (*AlterEventTriggerStmt) stmt()            {}
func (*CreateRuleStmt) stmt()                   {}
func (*CreatePolicyStmt) stmt()                 {}
func (*AlterPolicyStmt) stmt()                  {}
func (*CreateCastStmt) stmt()                   {}
func (*CreateTransformStmt) stmt()              {}
func (*CreateLanguageStmt) stmt()               {}
func (*AlterObjectStmt) stmt()                  {}
func (*DefineStmt) stmt()                       {}
func (*CreateTypeStmt) stmt()                   {}
func (*AlterTypeStmt) stmt()                    {}
func (*AlterEnumStmt) stmt()                    {}
func (*CreateDomainStmt) stmt()                 {}
func (*AlterDomainStmt) stmt()                  {}
func (*AlterOperatorStmt) stmt()                {}
func (*CreateOperatorClassStmt) stmt()          {}
func (*CreateOperatorFamilyStmt) stmt()         {}
func (*AlterOperatorFamilyStmt) stmt()          {}
func (*CreateConversionStmt) stmt()             {}
func (*AlterTextSearchDictionaryStmt) stmt()    {}
func (*AlterTextSearchConfigurationStmt) stmt() {}
func (*CreateStatisticsStmt) stmt()             {}
func (*AlterStatisticsStmt) stmt()              {}
func (*CreateAccessMethodStmt) stmt()           {}
func (*CreateSequenceStmt) stmt()               {}
func (*AlterSequenceStmt) stmt()                {}
func (*CreateSchemaStmt) stmt()                 {}
func (*CreateExtensionStmt) stmt()              {}
func (*AlterExtensionStmt) stmt()               {}
func (*ForeignDataWrapperStmt) stmt()           {}
func (*CreateServerStmt) stmt()                 {}
func (*AlterServerStmt) stmt()                  {}
func (*UserMappingStmt) stmt()                  {}
func (*ImportForeignSchemaStmt) stmt()          {}
func (*CreatePublicationStmt) stmt()            {}
func (*AlterPublicationStmt) stmt()             {}
func (*CreateSubscriptionStmt) stmt()           {}
func (*AlterSubscriptionStmt) stmt()            {}
func (*CreateTableAsStmt) stmt()                {}
func (*AlterTablespaceMoveStmt) stmt()          {}
