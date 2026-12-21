# Dual-Mode Experiments: Post-Launch Monitoring Guide

**Purpose:** Track dual-mode experiments feature adoption, health, and user experience  
**Duration:** 4 weeks post-launch  
**Review Cadence:** Daily (week 1), Weekly (weeks 2-4)  

---

## Week 1: Stability Focus

### Daily Monitoring (5 minutes each day)

#### 1. Controller Health
```bash
# Every morning, check controller status
kubectl get deployment -n expo-system
kubectl get pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager

# Check logs for errors
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager \
  --since=24h | grep -i error | tail -10

# Alert if:
# - Pod not Running
# - Error rate > 5% of logs
# - Memory usage > 500Mi
# - CPU usage > 200m
```

#### 2. Feature Usage
```bash
# Count total experiments by mode
kubectl get experiment -A -o jsonpath='{.items[*].spec}' | grep -o '"mode":"[^"]*"' | sort | uniq -c

# Alert if:
# - Any critical errors in event logs
# - Unexpected reconciliation failures
```

#### 3. User Reported Issues
```bash
# Check support channels for:
# - Synced mode not working
# - Dynamic mode traffic issues
# - CLI tool validation errors
# - Documentation clarity issues
```

### Weekly Summary (Friday)
```markdown
# Dual-Mode Experiments: Week 1 Status

## Metrics
- Controller uptime: ___%
- Experiment success rate: ___%
- Synced mode adoption: __ experiments
- Dynamic mode adoption: __ experiments

## Issues
- [x] Issue 1: Description
- [x] Issue 2: Description

## Actions Taken
- Documented common questions
- Updated troubleshooting guide
- Assisted X teams with adoption

## Next Week Focus
- Monitor performance at scale
- Gather detailed user feedback
```

---

## Weeks 2-4: Adoption & Optimization

### Weekly Monitoring Schedule

#### Monday: Adoption Review
```bash
# How many teams are using dual-mode?
kubectl get experiment -A -l app.kubernetes.io/managed-by=expo | wc -l
# Expected: Increasing week-over-week

# Mode breakdown
kubectl get experiment -A -o json | jq '[.items[].metadata.name | test("-dyn-")] | group_by(.) | map({mode: (if .[0] then "dynamic" else "synced" end), count: length})'

# Document:
- Teams using synced mode
- Teams using dynamic mode
- Teams using both
```

#### Tuesday: Performance Analysis
```bash
# Controller metrics (from prometheus or monitoring system)
rate(expo_experiments_reconciled_total[5m])    # Reconciliation rate
histogram_quantile(0.99, expo_reconciliation_duration_seconds)  # p99 latency
rate(expo_experiments_reconciled_total{result="error"}[5m])     # Error rate

# Document:
- Peak reconciliation rate
- p99 latency trend
- Error rate trend
- Any anomalies

# Alert if:
# - p99 latency > 2s
# - Error rate > 1%
# - Memory growing unbounded
```

#### Wednesday: Feature Completeness
```bash
# Verify features working as designed
Tests to run:
- [ ] Synced mode: Git changes reflect in K8s
- [ ] Dynamic mode: Live traffic adjustment works
- [ ] TTL cleanup: Automatic expiry happens
- [ ] Naming: No collisions with syn/dyn prefixes
- [ ] Labels: Ownership labels correct

# Document any deviations
```

#### Thursday: User Feedback
```bash
# Review feedback from:
- Slack channels: #expo, #experiments
- GitHub issues with 'dual-mode' label
- Support tickets mentioning synced/dynamic
- 1-on-1s with early adopter teams

# Document:
- Common praise (what works well)
- Common complaints (what could improve)
- Feature requests
- Documentation gaps
```

#### Friday: Weekly Report
```markdown
# Dual-Mode Experiments: Week X Report

## Adoption Metrics
- Total experiments: X
- Synced mode: X (Y%)
- Dynamic mode: X (Z%)
- Week-over-week growth: +X%

## Performance Metrics
- Controller uptime: 99.X%
- Reconciliation p99: Xms
- Error rate: X%
- Peak concurrent experiments: X

## User Feedback Summary
### Praise
- "Love that I can use GitOps with dynamic control"
- Other positive feedback...

### Issues
- Issue 1: Root cause, impact, timeline to fix
- Issue 2: Root cause, impact, timeline to fix

## Planned Improvements
1. [Issue 1 fix] - ETA: [date]
2. [Documentation update] - ETA: [date]
3. [Performance optimization] - ETA: [date]

## Blockers
- None / [Description if any]

## Next Week
- Focus on X
- Interview Y teams about experience
- Improve Z documentation
```

---

## Key Metrics Dashboard

### Essential Metrics
```
Adoption:
├─ Synced-mode experiments (should be > 0)
├─ Dynamic-mode experiments (should be > 0)
├─ Teams using dual-mode (track growth)
└─ Total experiment count (baseline)

Performance:
├─ Controller uptime (target: > 99.5%)
├─ Reconciliation p99 latency (target: < 1s)
├─ Reconciliation error rate (target: < 0.1%)
├─ Pod memory usage (target: < 256Mi)
└─ Pod CPU usage (target: < 100m avg)

Feature Correctness:
├─ Synced mode: Git changes apply (verify weekly)
├─ Dynamic mode: Live adjustments work (verify weekly)
├─ TTL cleanup: Automatic expiry (verify weekly)
└─ Naming: No collisions (verify weekly)
```

### Prometheus Queries
```promql
# Daily uptime
up{job="expo-controller"} == 1

# Success rate by mode
sum(rate(expo_experiments_reconciled_total{result="success"}[5m])) by (mode)
  / sum(rate(expo_experiments_reconciled_total[5m])) by (mode)

# P99 latency trend
histogram_quantile(0.99, rate(expo_reconciliation_duration_seconds_bucket[5m]))

# Error spike detector
rate(expo_experiments_reconciled_total{result="error"}[5m]) > 0.01
```

---

## Escalation Path

### Low Priority (Fix This Week)
- Documentation unclear on one topic
- Minor CLI output formatting issue
- One team needs assistance

**Action:** Schedule meeting, update docs

### Medium Priority (Fix This Sprint)
- Performance degradation under load
- One feature not working as documented
- Multiple teams hitting same issue

**Action:** Debug, create patch, test, deploy

### High Priority (Fix ASAP)
- Controller crashing or restarting
- Data loss or corruption
- Security vulnerability
- Service unavailable

**Action:** Page on-call, start incident response, consider rollback

---

## User Interview Template (Week 2-4)

Schedule brief 15-minute calls with early adopter teams:

```markdown
# Interview: [Team Name] - [Date]

## Background
- How many experiments do they run?
- GitOps tool they use: [ArgoCD/Flux/Other]
- What features matter most?

## Experience Questions
1. How easy was it to adopt dual-mode?
   - [ ] Very easy (1-2 hours)
   - [ ] Easy (2-4 hours)
   - [ ] Moderate (1 day)
   - [ ] Difficult (> 1 day)

2. What's working well?
   - [Response]

3. What's frustrating or missing?
   - [Response]

4. How would you rate the documentation?
   - [ ] Excellent
   - [ ] Good
   - [ ] Needs improvement
   - [Specific gaps]

5. What features would you like next?
   - [Response]

## Feedback Summary
[Key insights]

## Action Items
- [ ] Fix documentation issue X
- [ ] Consider feature request Y
- [ ] Follow up with team on Z
```

---

## Issue Triage Process

### When Issue Reported

1. **Reproduce** (5 min)
   - Try to reproduce on staging
   - Check if it's known limitation
   - Gather logs/context

2. **Classify** (5 min)
   - Severity: Critical / High / Medium / Low
   - Type: Bug / Documentation / Feature Request
   - Mode: Synced / Dynamic / Both

3. **Communicate** (2 min)
   - Acknowledge issue
   - Provide timeline
   - Share workaround if available

4. **Fix & Verify** (varies)
   - Root cause analysis
   - Implement fix
   - Test on staging
   - Deploy to production
   - Confirm resolution with reporter

---

## Weekly Retrospective (Friday, 30 min)

### Attendees
- On-call engineer
- DevOps lead
- Product manager
- 1-2 engineers

### Agenda
1. **Metrics Review** (10 min)
   - Uptime, performance, errors
   - Adoption, feature usage
   - Any anomalies?

2. **User Feedback** (10 min)
   - What's working well?
   - What's not working?
   - What do they want next?

3. **Issue Review** (5 min)
   - Bugs found and fixed
   - Documentation issues resolved
   - Feature requests logged

4. **Action Items** (5 min)
   - Improvements to make
   - Docs to update
   - Performance optimizations
   - Timeline for next improvements

---

## End-of-Month Report (Week 4)

```markdown
# Dual-Mode Experiments: 4-Week Post-Launch Report

## Adoption
- Total experiments: X
- Synced mode: X (Y% of total)
- Dynamic mode: X (Z% of total)
- Teams using feature: X
- Growth rate: X% week-over-week

## Performance
- Controller uptime: 99.X%
- Average reconciliation time: Xms
- P99 reconciliation time: Xms
- Error rate: X%
- Performance vs baseline: [same / improved / degraded]

## Issues Addressed
1. [Issue 1] - [Resolution]
2. [Issue 2] - [Resolution]
3. [Issue 3] - [Resolution]

## User Feedback Summary
- Overall satisfaction: [score/comments]
- Most praised features: [list]
- Most requested improvements: [list]
- Documentation quality: [assessment]

## Lessons Learned
1. What went well
2. What could be better
3. What surprised us
4. Changes for next feature release

## Recommendations
1. [Fix/improve X] - Priority: High/Medium/Low
2. [Add feature Y] - Priority: High/Medium/Low
3. [Update docs Z] - Priority: High/Medium/Low

## Next Phase
- Target adoption: X experiments by [date]
- Planned improvements: [list]
- Timeline: [specify]

## Sign-Off
- Engineering Lead: _______ Date: _______
- Product Manager: _______ Date: _______
- DevOps Lead: _______ Date: _______
```

---

## Success Criteria (End of Week 4)

✅ **All must be true for successful launch:**

1. **Stability**
   - [ ] Controller uptime > 99.5%
   - [ ] Error rate < 0.1%
   - [ ] No critical bugs reported
   - [ ] Performance baseline maintained

2. **Adoption**
   - [ ] At least 2 teams actively using synced mode
   - [ ] At least 2 teams actively using dynamic mode
   - [ ] Teams able to self-serve with documentation
   - [ ] Positive user feedback overall

3. **Documentation**
   - [ ] No "frequently asked" questions about documented features
   - [ ] Users can find answers without support tickets
   - [ ] Examples work as documented
   - [ ] Troubleshooting guide resolves 80% of issues

4. **Feature Correctness**
   - [ ] Synced mode isolation verified
   - [ ] Dynamic mode control verified
   - [ ] TTL cleanup verified
   - [ ] Naming convention prevents collisions

5. **Future Readiness**
   - [ ] Team comfortable maintaining feature
   - [ ] Runbooks updated for on-call
   - [ ] Metrics alerts configured
   - [ ] Improvement plan documented

---

## Resources

### Dashboards
- Grafana Dashboard: [link]
- Prometheus: [link]
- Alert Rules: [link]

### Documentation
- Feature Guide: `docs/helm-templating-dual-mode.md`
- Best Practices: `docs/best-practices.md`
- Troubleshooting: `docs/troubleshooting.md`

### Contact
- On-Call: [slack channel]
- Support: [email]
- Product: [person]

---

**Next Review Date:** [Week 5 date]  
**Last Updated:** [Date]  
**Owner:** [Platform Team Lead]
