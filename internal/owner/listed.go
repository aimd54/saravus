// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package owner

import (
	"slices"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/sender"
)

// Account is a workload that acts for many teams: it states each job's
// team, and writes to its own job namespaces only.
type Account struct {
	jobNamespaces []string
	Rate          config.Rate
}

// MayUse reports whether the account may write to a job namespace.
func (a Account) MayUse(jobNamespace string) bool {
	return slices.Contains(a.jobNamespaces, jobNamespace)
}

// Listed holds the workloads that act for many teams. The zero value lists
// none.
type Listed struct {
	accounts map[identity]Account
	kept     map[string]bool
}

// identity is a token's issuer and subject: one ServiceAccount name under
// two issuers is two senders.
type identity struct{ issuer, subject string }

// List reads the workloads each issuer's actsFor lists.
func List(senders []config.Sender) Listed {
	l := Listed{accounts: map[identity]Account{}, kept: map[string]bool{}}
	for _, s := range senders {
		for _, a := range s.ActsFor {
			l.accounts[identity{s.Issuer, "system:serviceaccount:" + a.Namespace + ":" + a.Name}] = Account{a.JobNamespaces, a.Rate}
			for _, ns := range a.JobNamespaces {
				l.kept[ns] = true
			}
		}
	}
	return l
}

// Find gives the account s is listed as.
func (l Listed) Find(s sender.Sender) (Account, bool) {
	if s.Kind != sender.Workload {
		return Account{}, false
	}
	a, ok := l.accounts[identity{s.Issuer, s.Subject}]
	return a, ok
}

// Keeps reports whether a job namespace is kept for a listed workload.
func (l Listed) Keeps(jobNamespace string) bool { return l.kept[jobNamespace] }
