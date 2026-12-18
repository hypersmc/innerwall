package api

import (
 "context"
 "errors"
 "net/http"
 "time"

 "github.com/google/uuid"
 "github.com/nolateral/nolateral/internal/compiler"
 "github.com/nolateral/nolateral/internal/policy"
)

type TemplateStore interface {
 PreviewTemplates(context.Context) (*compiler.TemplatePreview,error)
 ListTemplates(context.Context) ([]policy.Template,error)
 GetTemplate(context.Context,uuid.UUID) (*policy.Template,error)
 CreateTemplate(context.Context,*policy.Template) error
 UpdateTemplate(context.Context,*policy.Template,string) error
 DeleteTemplate(context.Context,uuid.UUID,string) error
}

type templateInput struct {
 Name string `json:"name"`
 Description string `json:"description"`
 RulesetIDs []uuid.UUID `json:"ruleset_ids"`
 WorkloadIDs []uuid.UUID `json:"workload_ids"`
 DraftRules []policy.DraftFlowRule `json:"draft_rules"`
}
type templateOutput struct {
 templateInput
 ID uuid.UUID `json:"id"`
 Version string `json:"version"`
 CreatedAt time.Time `json:"created_at"`
 UpdatedAt time.Time `json:"updated_at"`
}
func templateJSON(t *policy.Template) templateOutput {
 return templateOutput{templateInput:templateInput{Name:t.Name,Description:t.Description,RulesetIDs:append([]uuid.UUID{},t.RulesetIDs...),WorkloadIDs:append([]uuid.UUID{},t.WorkloadIDs...),DraftRules:append([]policy.DraftFlowRule{},t.DraftRules...)},ID:t.ID,Version:policy.FormatVersion(t.Version),CreatedAt:t.CreatedAt,UpdatedAt:t.UpdatedAt}
}
func (s *Server) templateError(w http.ResponseWriter,err error) {
 switch {
 case errors.Is(err,policy.ErrTemplateUnknown):
  writeProblem(w,problemNotFound)
 case errors.Is(err,policy.ErrInvalidTemplate):
  writeProblem(w,finding("template","invalid-template","Invalid template or missing reference"))
 case errors.Is(err,policy.ErrInUse):
  writeProblem(w,Problem{Type:ProblemInUse,Title:"Conflict",Status:http.StatusConflict,Detail:"Remove draft assignments before deleting the template"})
 default:
  s.writeProblemFor(w,err)
 }
}
func (s *Server) listTemplates(w http.ResponseWriter,r *http.Request) {
 if s.templates==nil {writeProblem(w,problemInternal);return}
 rows,err:=s.templates.ListTemplates(r.Context())
 if err!=nil {s.templateError(w,err);return}
 out:=make([]templateOutput,0,len(rows))
 for i:=range rows {out=append(out,templateJSON(&rows[i]))}
 writeJSON(w,out)
}
func (s *Server) getTemplate(w http.ResponseWriter,r *http.Request) {
 if s.templates==nil {writeProblem(w,problemInternal);return}
 id,ok:=pathUUID(w,r,"id");if !ok{return}
 t,err:=s.templates.GetTemplate(r.Context(),id)
 if err!=nil{s.templateError(w,err);return}
 w.Header().Set("ETag",versionTag(policy.FormatVersion(t.Version)))
 writeJSON(w,templateJSON(t))
}
func (s *Server) createTemplate(w http.ResponseWriter,r *http.Request) {
 if s.templates==nil {writeProblem(w,problemInternal);return}
 var in templateInput
 if !decodeJSON(w,r,&in){return}
 t:=&policy.Template{ID:uuid.New(),Name:in.Name,Description:in.Description,RulesetIDs:in.RulesetIDs,WorkloadIDs:in.WorkloadIDs,DraftRules:in.DraftRules}
 if err:=s.templates.CreateTemplate(r.Context(),t);err!=nil{s.templateError(w,err);return}
 w.Header().Set("ETag",versionTag(policy.FormatVersion(t.Version)))
 w.Header().Set("Location",APIPrefix+"/policy-templates/"+t.ID.String())
 writeJSONStatus(w,http.StatusCreated,templateJSON(t))
}
func (s *Server) putTemplate(w http.ResponseWriter,r *http.Request) {
 if s.templates==nil {writeProblem(w,problemInternal);return}
 id,ok:=pathUUID(w,r,"id");if !ok{return}
 version,ok:=ifMatch(w,r);if !ok{return}
 var in templateInput
 if !decodeJSON(w,r,&in){return}
 t:=&policy.Template{ID:id,Name:in.Name,Description:in.Description,RulesetIDs:in.RulesetIDs,WorkloadIDs:in.WorkloadIDs,DraftRules:in.DraftRules}
 if err:=s.templates.UpdateTemplate(r.Context(),t,version);err!=nil{s.templateError(w,err);return}
 w.Header().Set("ETag",versionTag(policy.FormatVersion(t.Version)))
 writeJSON(w,templateJSON(t))
}
func (s *Server) deleteTemplate(w http.ResponseWriter,r *http.Request) {
 if s.templates==nil {writeProblem(w,problemInternal);return}
 id,ok:=pathUUID(w,r,"id");if !ok{return}
 version,ok:=ifMatch(w,r);if !ok{return}
 if err:=s.templates.DeleteTemplate(r.Context(),id,version);err!=nil{s.templateError(w,err);return}
 w.WriteHeader(http.StatusNoContent)
}
