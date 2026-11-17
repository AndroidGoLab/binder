package bootstrap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
)

// NativeGitObjects owns one actual selected Git batch and its protocol pipes.
// Read and Close are serialized by its owner. Context cancellation may close the
// owned pipes and kill ONLY this direct child; descendant custody is external.
// Caller resources/Files remain borrowed; no wrapper transparency is inferred.
//
// Example: sparse trees and later exact owner blobs share the SAME object session.
type NativeGitObjects struct {
	process *os.Process
	input *os.File
	outputPipe *os.File
	output *bufio.Reader
	format string
	ctx context.Context
	waitDone chan struct{}
	waitErr error
	stopCancellation chan struct{}
	cancelDone chan struct{}
	cancelErr error
	closePipesOnce sync.Once
	closePipesErr error
	failed bool
	closed bool
}

// OpenNativeGitObjects starts selected Git with raw caller env and held actual cwd.
// ONLY GIT_NO_LAZY_FETCH=1 is deliberately prepended for local immutable capture;
// all original env entries/order/duplicates remain intact behind it. This does not
// constrain arbitrary wrapper/network/helper effects or alter native generation env.
// Actual protocol stdin/stdout replace those positions; remaining Files stay exact.
//
// Example: duplicate GIT_OBJECT_DIRECTORY uses native first-wins, not exec.Cmd dedup.
func OpenNativeGitObjects(
	ctx context.Context,
	command NativeGoCommand,
	format string,
) (*NativeGitObjects, error) {
	if command.Caller == nil || command.Argv0 == "" || len(command.Files) < 3 { return nil, errors.New("native Git batch requires actual caller, argv0 and descriptor layout") }
	if _, err := indexDigest(nil, format); err != nil { return nil, err }
	if err := ctx.Err(); err != nil { return nil, err }
	environment := append([]string{"GIT_NO_LAZY_FETCH=1"}, command.Caller.Environment()...)
	command.Caller.mu.Lock()
	defer command.Caller.mu.Unlock()
	argv, attributes, err := command.nativeProcessLocked(environment, "cat-file", "--batch")
	if err != nil { return nil, err }
	inputReader, inputWriter, err := os.Pipe()
	if err != nil { return nil, err }
	outputReader, outputWriter, err := os.Pipe()
	if err != nil { return nil, errors.Join(err, inputReader.Close(), inputWriter.Close()) }
	attributes.Files[0], attributes.Files[1] = inputReader, outputWriter
	process, err := os.StartProcess(command.Caller.program, argv, attributes)
	if err != nil { return nil, errors.Join(err, inputReader.Close(), inputWriter.Close(), outputReader.Close(), outputWriter.Close()) }
	if err := errors.Join(inputReader.Close(), outputWriter.Close()); err != nil {
		killErr := killNativeObjectProcess(process)
		_, waitErr := process.Wait()
		return nil, errors.Join(err, killErr, waitErr, inputWriter.Close(), outputReader.Close())
	}
	objects := &NativeGitObjects{process:process,input:inputWriter,outputPipe:outputReader,output:bufio.NewReader(outputReader),format:format,ctx:ctx,waitDone:make(chan struct{}),stopCancellation:make(chan struct{}),cancelDone:make(chan struct{})}
	go objects.waitProcess()
	go objects.watchCancellation()
	return objects, nil
}

// Read uses the SAME framing/hash verifier as the existing object implementation.
// Failure marks this batch unusable; no resynchronization, retry or fallback occurs.
//
// Example: an exact tree OID cannot silently resolve to working-tree or HEAD data.
func (g *NativeGitObjects) Read(oid string) (GitObject, error) {
	if g.closed || g.failed { return GitObject{}, errors.New("native Git object session is closed or failed") }
	if err := g.ctx.Err(); err != nil { g.failed = true; return GitObject{}, err }
	object, err := readGitObject(g.input, g.output, g.format, oid)
	err = errors.Join(err, g.ctx.Err())
	if err != nil { g.failed = true; return GitObject{},err }
	return object,nil
}

// Close closes owned protocol ends once and waits the actual direct child/workers.
// Context remains effective DURING that wait; caller supplies its real lifetime.
// Without cancellation, a wrapper ignoring EOF can still block: no timeout/family
// guarantee is fabricated. This never closes borrowed Files/caller/root or user data.
//
// Example: a failed batch is terminated, never reused for another object's bytes.
func (g *NativeGitObjects) Close() error {
	if g.closed { return nil }
	g.closed = true
	pipeErr := g.closePipes()
	var killErr error
	if g.failed { killErr = killNativeObjectProcess(g.process) }
	<-g.waitDone
	close(g.stopCancellation)
	<-g.cancelDone
	return errors.Join(pipeErr, killErr, g.waitErr, g.cancelErr, g.ctx.Err())
}

// closePipes serializes cancellation/Close of the same ACTUALLY owned descriptors.
//
// Example: errors are retained once, not hidden by a second os.File.Close attempt.
func (g *NativeGitObjects) closePipes() error {
	g.closePipesOnce.Do(func() { g.closePipesErr = errors.Join(g.input.Close(), g.outputPipe.Close()) })
	return g.closePipesErr
}

// waitProcess publishes its actual sole Wait before closing the completion channel.
//
// Example: nobody infers process exit or reaps an unrelated PID by name.
func (g *NativeGitObjects) waitProcess() {
	state, err := g.process.Wait()
	if err == nil && !state.Success() { err = fmt.Errorf("native selected Git batch: %s", state.String()) }
	g.waitErr = err
	close(g.waitDone)
}

// watchCancellation stays alive until Close, including after direct child exit.
// This lets cancellation unblock an owned read held open by another writer; that
// writer is NOT itself killed or claimed settled by closing our own reader.
//
// Example: direct child completion is not equated with whole-family completion.
func (g *NativeGitObjects) watchCancellation() {
	select {
	case <-g.ctx.Done(): g.cancelErr = errors.Join(g.ctx.Err(), killNativeObjectProcess(g.process), g.closePipes())
	case <-g.stopCancellation:
	}
	close(g.cancelDone)
}

// killNativeObjectProcess addresses only the actual os.Process this owner started.
// An already reaped own process is an expected completion race, not a kill failure.
//
// Example: cancellation racing a normal direct exit never targets a reused PID.
func killNativeObjectProcess(process *os.Process) error {
	err := process.Kill()
	if errors.Is(err, os.ErrProcessDone) { return nil }
	return err
}
